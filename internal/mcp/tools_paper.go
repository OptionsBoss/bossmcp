package mcp

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	api "github.com/OptionsBoss/boss-api"

	"github.com/OptionsBoss/bossmcp/internal/secrets"
	"github.com/OptionsBoss/bossmcp/internal/site"
)

// Paper tools: the site's paper trading analysis -- P&L, Greeks, margin,
// the position's shape, and the signals that often lead a trader to
// adjust (a tested short leg, high margin use, gamma near expiry, most of
// the profit already captured) -- plus its priced roll and adjustment
// alternatives. Read-only and simulated: nothing here touches an account.
// They work on a hypothetical structure, on a real position (legs with
// their fill prices, e.g. from venue_get_positions), or on a position a
// previous call returned; every answer carries a link that opens it in the
// site's paper trading page.

const paperNote = "Simulated with BOSS's mainnet market data; signals are facts that often lead traders to consider adjusting, not advice."

type paperIn struct {
	Venue    string `json:"venue,omitempty" jsonschema:"venue of the legs (with legs)"`
	Currency string `json:"currency,omitempty" jsonschema:"underlying, e.g. BTC (with legs)"`
	// Legs describe the structure; Position replaces them with an exact
	// position from an earlier paper_analyze.
	Legs        []api.PaperLegInput `json:"legs,omitempty" jsonschema:"the structure: instrument, side (buy/sell), ratio, and optionally the fill price in USD (for a real position)"`
	Position    map[string]any      `json:"position,omitempty" jsonschema:"the position object an earlier paper_analyze returned, to analyze exactly that again"`
	Qty         float64             `json:"qty,omitempty" jsonschema:"units of the structure; default 1"`
	Collateral  float64             `json:"collateral_usd,omitempty" jsonschema:"account collateral in USD, to get margin use and the margin signal"`
	MarginModel string              `json:"margin_model,omitempty" jsonschema:"pm (portfolio, default) or std"`
	Strategy    string              `json:"strategy,omitempty" jsonschema:"the BOSS strategy slug this structure is, if known: names it on the site and lets rolls keep its shape"`
	Lang        string              `json:"lang,omitempty"`
}

type paperAdjustIn struct {
	paperIn
	Mode  string `json:"mode,omitempty" jsonschema:"adjust (default: close or move a leg, add a wing, convert into a strategy, hedge with a perpetual/future) or roll (to a later expiry)"`
	Limit int    `json:"limit,omitempty" jsonschema:"how many alternatives; default 8"`
}

type paperAnalyzeOut struct {
	api.PaperAnalysis
	// Position shadows the embedded raw JSON: to the agent it's an object
	// to pass back as paper_analyze/paper_suggest_adjustments' position.
	Position map[string]any `json:"position" jsonschema:"this exact position, in BOSS's paper format: pass it back as position to analyze it again or price its adjustments"`
	URL      string         `json:"url" jsonschema:"opens this position in the BOSS site's paper trading page (imported into the user's browser), with live charts and roll/adjust"`
	Note     string         `json:"note"`
}

type paperAdjustOut struct {
	api.PaperAdjustments
	URL  string `json:"url" jsonschema:"opens this position in the BOSS site's paper trading page, where Roll/Adjust show the same alternatives with payoff charts"`
	Note string `json:"note"`
}

func (in paperIn) input(lang string) (site.PaperInput, error) {
	out := site.PaperInput{Exchange: in.Venue, Currency: strings.ToUpper(in.Currency), Legs: in.Legs,
		Qty: in.Qty, Collateral: in.Collateral, MarginModel: in.MarginModel, Lang: lang}
	if len(in.Position) > 0 {
		raw, err := json.Marshal(in.Position)
		if err != nil {
			return out, invalidArgument("position is not a paper position")
		}
		out.Position = raw
		return out, nil
	}
	if in.Venue == "" || in.Currency == "" || len(in.Legs) == 0 {
		return out, invalidArgument("give either position, or venue, currency and legs")
	}
	return out, nil
}

// paperShareURL is the site's own paper share link (boss.js's
// sharePaper/importSharedPaper): /paper#share= + base64url of the record
// the page stores. Opening it asks the user to import the position into
// their browser's paper trading -- nothing is sent to the server.
func (l links) paperShareURL(lang string, position json.RawMessage, exchange, currency, slug, name string) string {
	if l.base == "" || len(position) == 0 {
		return ""
	}
	id := make([]byte, 6)
	rand.Read(id)
	if name == "" {
		name = "BOSSMCP"
	}
	rec, _ := json.Marshal(map[string]any{
		"id": "mcp-" + hex.EncodeToString(id), "slug": slug, "name": name,
		"query": url.Values{"exchange": {exchange}, "currency": {currency}}.Encode(),
		"pos":   position,
	})
	return l.page(lang, "/paper", nil) + "#share=" + base64.RawURLEncoding.EncodeToString(rec)
}

func addPaperTools(s *sdk.Server, src *site.Client, defLang string, env *toolEnv) {
	l := newLinks(src)
	ro := &sdk.ToolAnnotations{ReadOnlyHint: true}
	common := edits{
		"venue": oneOf(secrets.Venues...), "lang": oneOf(api.Langs...), "margin_model": oneOf("pm", "std"),
		"qty": positive, "collateral_usd": positive,
		// Each leg's side and size, constrained inside the array's items.
		"legs": func(s *jsonschema.Schema) {
			if s.Items == nil {
				return
			}
			props := s.Items.Properties
			oneOf("buy", "sell")(props["side"])
			one := 1.0
			props["ratio"].Minimum = &one
			positive(props["price_usd"])
		},
	}
	strategyName := func(ctx context.Context, slug, lang string) string {
		if slug == "" {
			return ""
		}
		if st, err := src.Strategy(ctx, slug, lang); err == nil {
			return st.Name
		}
		return ""
	}

	addTool(s, env, &sdk.Tool{Name: "paper_analyze", Annotations: ro,
		InputSchema: schemaFor[paperIn](common),
		Description: "Analyze an options structure the way BOSS's paper trading does: P&L if closed now (book and mid), Greeks, per-leg prices, max profit/loss, breakevens and probability of profit, margin use (with collateral), and signals that often lead a trader to adjust. Works on a hypothetical structure (legs at today's prices), a real position (legs with their fill prices, e.g. from venue_get_positions), or an earlier result's position. Returns a link that opens it in the site's paper trading. " + paperNote},
		func(ctx context.Context, _ *sdk.CallToolRequest, in paperIn) (*sdk.CallToolResult, paperAnalyzeOut, error) {
			lang, err := resolveLang(in.Lang, defLang)
			if err != nil {
				return nil, paperAnalyzeOut{}, err
			}
			pin, err := in.input(lang)
			if err != nil {
				return nil, paperAnalyzeOut{}, err
			}
			a, err := src.PaperAnalyze(ctx, pin)
			if err != nil {
				return nil, paperAnalyzeOut{}, siteErr(err)
			}
			var pos map[string]any
			json.Unmarshal(a.Position, &pos)
			return nil, paperAnalyzeOut{
				PaperAnalysis: a, Position: pos, Note: paperNote,
				URL: l.paperShareURL(lang, a.Position, a.Exchange, a.Currency, in.Strategy, strategyName(ctx, in.Strategy, lang)),
			}, nil
		})

	adjust := edits{"mode": oneOf("adjust", "roll"), "limit": func(s *jsonschema.Schema) {
		lo, hi := 1.0, 50.0
		s.Minimum, s.Maximum = &lo, &hi
	}}
	for k, v := range common {
		adjust[k] = v
	}
	addTool(s, env, &sdk.Tool{Name: "paper_suggest_adjustments", Annotations: ro,
		InputSchema: schemaFor[paperAdjustIn](adjust),
		Description: "Price the alternatives to holding a position, as BOSS's paper trading does: adjustments (close or move a leg, add a wing, turn it into a catalog strategy, delta-hedge with a perpetual/future) or rolls to later expiries. Each comes with its trades, cost (negative: credit) and the position it leaves (max profit/loss, breakevens, probability of profit, Greeks); the efficient ones -- unbeaten on cost, max loss and probability of profit at once -- come first, next to keeping it and closing it. Nothing is traded. " + paperNote},
		func(ctx context.Context, _ *sdk.CallToolRequest, in paperAdjustIn) (*sdk.CallToolResult, paperAdjustOut, error) {
			lang, err := resolveLang(in.Lang, defLang)
			if err != nil {
				return nil, paperAdjustOut{}, err
			}
			pin, err := in.input(lang)
			if err != nil {
				return nil, paperAdjustOut{}, err
			}
			// The adjust/roll engine works on an exact position: price the
			// legs into one first when given legs.
			if len(pin.Position) == 0 {
				a, err := src.PaperAnalyze(ctx, pin)
				if err != nil {
					return nil, paperAdjustOut{}, siteErr(err)
				}
				pin = site.PaperInput{Position: a.Position, Lang: lang}
			}
			mode, limit := in.Mode, in.Limit
			if mode == "" {
				mode = "adjust"
			}
			if limit == 0 {
				limit = 8
			}
			res, err := src.PaperAdjust(ctx, pin, mode, in.Strategy, limit)
			if err != nil {
				return nil, paperAdjustOut{}, siteErr(err)
			}
			var head struct {
				X string `json:"x"`
				C string `json:"c"`
			}
			json.Unmarshal(pin.Position, &head)
			return nil, paperAdjustOut{
				PaperAdjustments: res, Note: paperNote,
				URL: l.paperShareURL(lang, pin.Position, head.X, head.C, in.Strategy, strategyName(ctx, in.Strategy, lang)),
			}, nil
		})
}
