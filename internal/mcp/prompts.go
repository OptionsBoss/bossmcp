package mcp

import (
	"context"
	"fmt"
	"slices"
	"strings"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	api "github.com/OptionsBoss/boss-api"

	"github.com/OptionsBoss/bossmcp/internal/secrets"
)

// Prompts are ready-made requests a client offers the user as commands
// (Claude Code and opencode show them as slash commands): each one spells
// out the right sequence of tools and the conduct rules for its job, so
// the common workflows don't depend on the agent piecing them together
// from tool descriptions.

type promptDef struct {
	prompt *sdk.Prompt
	build  func(args map[string]string) (string, error)
}

func arg(name, desc string, required bool) *sdk.PromptArgument {
	return &sdk.PromptArgument{Name: name, Description: desc, Required: required}
}

var prompts = []promptDef{
	{
		prompt: &sdk.Prompt{
			Name:        "find_opportunities",
			Title:       "Find option structures",
			Description: "Run BOSS's scanner for a market view and present the best-ranked structures, with links to see each one on the site and an optional paper simulation.",
			Arguments: []*sdk.PromptArgument{
				arg("direction", "market view: bullish, bearish or neutral (default: any)", false),
				arg("currency", "underlying, e.g. BTC (default: any)", false),
				arg("venue", "deribit, okx or bybit (default: any)", false),
				arg("max_dte", "at most this many days to expiry (default: any)", false),
				arg("lang", "answer language: en, es or pt (default: BOSSMCP's)", false),
			},
		},
		build: func(a map[string]string) (string, error) {
			view := strings.ToLower(strings.TrimSpace(a["direction"]))
			if view != "" && !slices.Contains([]string{"bullish", "bearish", "neutral"}, view) {
				return "", fmt.Errorf("direction is bullish, bearish or neutral")
			}
			if v := strings.TrimSpace(a["venue"]); v != "" {
				if _, err := venueArg(v); err != nil {
					return "", err
				}
			}
			var scope []string
			for _, kv := range [][2]string{{"direction", view}, {"currency", strings.ToUpper(strings.TrimSpace(a["currency"]))},
				{"venue", strings.ToLower(strings.TrimSpace(a["venue"]))}, {"max_dte", strings.TrimSpace(a["max_dte"])}, {"lang", a["lang"]}} {
				if kv[1] != "" {
					scope = append(scope, kv[0]+"="+kv[1])
				}
			}
			filters := "no filters"
			if len(scope) > 0 {
				filters = strings.Join(scope, ", ")
			}
			return fmt.Sprintf(`Find option structures with BOSS's scanner (%s).

1. Call market_scan with those filters and limit 8, ranked by probability of profit unless I asked otherwise.
2. Show the candidates in a table: strategy, venue and underlying, expiry and days left, strikes, net cost or credit, max profit, max loss, reward/risk and probability of profit. Give each candidate's url and the scanner_url for the full ranking. Say how old the ranking is and that it is mainnet data, scored after execution costs.
3. Explain in plain words how the top 2-3 differ (risk shape, what they need the market to do); use trumae_get_strategy or trumae_get_concept for anything I may not know.
4. If I pick one, run paper_analyze on its legs (strategy set to its slug) and show the result, its signals and its url.

Do not place any order. If I want to trade one, follow plan_strategy_orders' steps: bossmcp_status, a priced plan, my explicit go-ahead in this conversation, then one approval for all its legs.`, filters), nil
		},
	},
	{
		prompt: &sdk.Prompt{
			Name:        "explain_strategy",
			Title:       "Explain an option strategy",
			Description: "Explain one of BOSS's option strategies: when to use it, how it's built, its risk and reward.",
			Arguments: []*sdk.PromptArgument{
				arg("strategy", "strategy name or slug, e.g. short iron condor", true),
				arg("lang", "answer language: en, es or pt (default: BOSSMCP's)", false),
			},
		},
		build: func(a map[string]string) (string, error) {
			return fmt.Sprintf(`Explain the option strategy "%s" using BOSSMCP's content%s.

1. Find it with trumae_search unless it is already an exact slug, then read it with trumae_get_strategy.
2. Cover: what it is; when to use it (market view, volatility, time); how it is built, leg by leg; maximum gain, maximum loss and breakevens; pros and cons; and the similar strategies it lists.
3. Explain any concept the reader may not know with trumae_get_concept.

This is an explanation only: do not call any venue_* or account_* tool.`, a["strategy"], langClause(a["lang"])), nil
		},
	},
	{
		prompt: &sdk.Prompt{
			Name:        "review_account",
			Title:       "Review my venue account",
			Description: "Summarize balances, open positions and open orders on a venue's default account, without changing anything.",
			Arguments:   []*sdk.PromptArgument{arg("venue", "deribit, okx or bybit (default deribit)", false)},
		},
		build: func(a map[string]string) (string, error) {
			v, err := venueArg(a["venue"])
			if err != nil {
				return "", err
			}
			return fmt.Sprintf(`Review my %s account through BOSSMCP without changing anything.

1. Call bossmcp_status and say which account and network you are looking at.
2. Call venue_get_balances, venue_get_positions and venue_list_orders for %s.
3. Summarize: equity and available funds per currency; each open position with its size, average price and unrealized P&L; each open order.
4. Run paper_analyze on the open option positions and report its signals -- tested legs, margin use, gamma near expiry, profit captured. Each position is a leg with ratio 1, its fill price (average_price_usd) and side (direction buy/sell), with qty set to its size; positions of the same size that form one structure (e.g. both legs of a strangle) can go together as one call. Add collateral_usd (the account's equity in USD) for the margin signal. Remember market data is mainnet if the account is testnet.
5. Point out anything that needs attention, and give the paper_analyze url so I can see it on the BOSS site. If a signal fired, offer to price alternatives with paper_suggest_adjustments.

Read only: do not call venue_place_order, venue_amend_order, venue_cancel_order or account_set_default.`, v, v), nil
		},
	},
	{
		prompt: &sdk.Prompt{
			Name:        "plan_strategy_orders",
			Title:       "Plan a strategy as orders",
			Description: "Turn one of BOSS's strategies into concrete limit orders on your default account: a priced plan for you to confirm, then one approval for all its legs.",
			Arguments: []*sdk.PromptArgument{
				arg("strategy", "strategy name or slug, e.g. bull call spread", true),
				arg("venue", "deribit, okx or bybit (default deribit)", false),
				arg("currency", "underlying, e.g. BTC (default BTC)", false),
				arg("expiry", "target expiry, e.g. 2026-10-09 or 'this Friday' (default: ask me)", false),
				arg("size", "size per leg in the underlying coin, e.g. 0.1 (default: ask me)", false),
			},
		},
		build: func(a map[string]string) (string, error) {
			v, err := venueArg(a["venue"])
			if err != nil {
				return "", err
			}
			ccy := strings.ToUpper(strings.TrimSpace(a["currency"]))
			if ccy == "" {
				ccy = "BTC"
			}
			return fmt.Sprintf(`Plan the option strategy "%s" on %s %s as concrete orders on my default account%s%s.

1. Call bossmcp_status: check that %s trading is supported, which default account and network you will use, and which networks orders may go to. Stop and tell me if anything blocks it.
2. Read the strategy's legs with trumae_get_strategy (trumae_search first if needed).
3. Pick the expiry with market_list_expiries and the strikes with market_get_chain. Use the price_unit fields for limit prices.
4. Run paper_analyze on those legs (strategy set to the slug) and show me a table: leg, instrument, side, amount, limit price (in price_unit and USD), plus the net cost or credit, maximum gain, maximum loss, breakevens and probability of profit it reports. Give its url (opens the plan in BOSS's paper trading) and the strategy page url from trumae_page_url. If the account is testnet, say that these prices are mainnet's and testnet's may differ.
5. Wait for my explicit go-ahead in this conversation. Do not place anything before it.
6. Then place all the legs with a single venue_place_orders call (venue_place_order if there is only one leg), the legs that reduce margin or risk first. I approve the whole list once, in a desktop notification that shows every leg. Then read each entry of results: if a leg was rejected or failed, tell me which legs are live. If I reject the list or it times out, nothing was sent. Don't retry, continue or undo on your own.`,
				a["strategy"], v, ccy, optClause(" for expiry ", a["expiry"]), optClause(", size ", a["size"]), v), nil
		},
	},
}

func langClause(lang string) string {
	if lang == "" {
		return ""
	}
	return fmt.Sprintf(", answering in %s (pass lang=%q to the content tools)", lang, lang)
}

func optClause(prefix, v string) string {
	if strings.TrimSpace(v) == "" {
		return ""
	}
	return prefix + strings.TrimSpace(v)
}

func venueArg(v string) (string, error) {
	v = strings.ToLower(strings.TrimSpace(v))
	if v == "" {
		return "deribit", nil
	}
	if !slices.Contains(secrets.Venues, v) {
		return "", fmt.Errorf("unknown venue %q: use deribit, okx or bybit", v)
	}
	return v, nil
}

func addPrompts(s *sdk.Server) {
	for _, d := range prompts {
		d := d
		s.AddPrompt(d.prompt, func(_ context.Context, req *sdk.GetPromptRequest) (*sdk.GetPromptResult, error) {
			args := req.Params.Arguments
			for _, a := range d.prompt.Arguments {
				if a.Required && strings.TrimSpace(args[a.Name]) == "" {
					return nil, fmt.Errorf("argument %q is required", a.Name)
				}
			}
			if l := args["lang"]; l != "" && !slices.Contains(api.Langs, l) {
				return nil, fmt.Errorf("unsupported lang %q: use en, es or pt", l)
			}
			text, err := d.build(args)
			if err != nil {
				return nil, err
			}
			text += "\n\nEnd your answer with BOSSMCP's disclaimer (the last text of every tool result), in my language."
			return &sdk.GetPromptResult{
				Description: d.prompt.Description,
				Messages:    []*sdk.PromptMessage{{Role: "user", Content: &sdk.TextContent{Text: text}}},
			}, nil
		})
	}
}
