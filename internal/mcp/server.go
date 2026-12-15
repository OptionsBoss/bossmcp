// Package mcp is BOSSMCP's MCP server: the tools and resources an AI
// client sees: the site's content, read-only (PROMPT.md §5.1/§5.4), and
// the user's venue accounts behind the consent gate (§5.2/§5.3).
//
// The package is named after what it serves; the SDK it builds on is
// imported as sdk to keep the two apart.
package mcp

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"os"
	"sync"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/OptionsBoss/bossmcp/internal/secrets"
	"github.com/OptionsBoss/bossmcp/internal/site"
	"github.com/OptionsBoss/bossmcp/internal/text"
)

const instructions = `BOSSMCP connects you to BOSS (trumae.tech), a reference on option
strategies for crypto venues (Deribit, OKX, Bybit), and, behind the
user's explicit approval, to the user's own venue accounts.

Start with bossmcp_status when a task may trade: it says which venues
can trade, through which default account, on which networks, whether
the BOSS site is reachable, and the user's BOSS pass (plan, expiry,
today's quota).

Learn: trumae_search or trumae_list_strategies, then trumae_get_strategy.
trumae_get_concept and trumae_get_glossary explain terms. Content tools
take lang (en, es, pt). Markdown links point to trumae:// resources.

Market: market_list_markets, market_list_expiries, then market_get_chain
or market_get_quote give real instrument names and prices. market_scan
runs BOSS's scanner: ranked structures across venues and expiries, scored
after costs, each with its legs (ready for paper_analyze) and a page url.
This data is the venues' MAINNET; testnet uses similar names at
different prices.

Paper (simulation, never trades): paper_analyze gives a structure's P&L,
Greeks, max profit/loss, breakevens, probability of profit, margin and
signals (a tested short leg, high margin use, gamma near expiry, most of
the profit captured); paper_suggest_adjustments prices rolls and
adjustments against keeping or closing. Both take hypothetical legs, a
real position (legs with fill prices from venue_get_positions), or the
position an earlier call returned.

Show, don't only tell: content, market and paper answers carry a url to
the BOSS site page that shows it live (payoff chart, Greeks, costs,
paper trading). trumae_page_url builds any other, already set up: a
strategy page on a venue/expiry/strike, the scanner with filters, a
dashboard. Offer the link whenever a chart or table would help the user.

Account, read-only, no approval: account_list_accounts,
venue_get_balances, venue_get_positions, venue_list_orders, and the
history of what the account did, on all three venues: venue_get_trades
(fills, with fees and the venue's realized P&L per fill where it gives
one) and venue_get_settlements (expiries and exercises). Realized P&L
over a period is the two together. You only ever see each venue's
default account.

Changes (account_set_default, venue_place_order, venue_amend_order,
venue_cancel_order and their batch forms venue_place_orders,
venue_amend_orders, venue_cancel_orders) show the user a preview in a
desktop notification, and nothing happens unless they click Approve.
Rules:
- Before calling one, state exactly what you will send (venue,
  instrument, side, amount, limit price) and get the user's agreement in
  the conversation. The notification is the last check, not the first.
- Orders are limit only, on options only (no futures or perpetuals), on
  Deribit, OKX and Bybit. An order's amount is always in the underlying
  coin (0.1 = 0.1 BTC). Its price is in the market tools' price_unit:
  coin per coin on Deribit and OKX (0.0125 BTC, not USD), USDC or USDT on
  Bybit. OKX trades whole contracts (BTC-USD: 0.01 BTC each), so its
  amounts are multiples of that; an amount that isn't comes back as
  invalid_argument before the user is asked.
- OKX and Bybit have no good_til_day, can't combine post_only with
  fill_or_kill or immediate_or_cancel, and can't turn post-only on or off
  in an open order (cancel and place a new one instead). Their cancels
  and amendments are acknowledged before they take effect: a cancelled
  order may come back as state cancel_requested; check venue_list_orders
  before telling the user it is gone.
- Orders go to the account's own network, testnet or MAINNET (real
  money); bossmcp_status and every account field say which. Say which in
  the conversation before asking for agreement.
- Amending keeps an order's post-only setting unless you pass post_only.
- One call is one approval. A single order is one call; for a structure
  with several legs use venue_place_orders (up to 8 orders): the user sees
  every leg and the estimated net, and approves them together with one
  click. That approval covers exactly the list you sent: to add or change
  anything, make a new call and a new approval. Do not split a batch to
  get around the leg limit without telling the user.
- A batch is not atomic: the orders go out one by one, in the order you
  give (put the legs that reduce margin or risk first). Read every entry
  of results. With on_error=stop (default) a venue rejection skips the
  rest; status "partial" means some orders are live, "unknown" that none is
  confirmed but one may be. Tell the user which,
  and don't continue, retry or undo on your own.
- Never retry an action the user rejected or let time out, unless they
  ask you to.

Errors are JSON {code, message}:
- invalid_argument, not_found: fix the input. Arguments that break a
  tool's schema come back as "validating arguments: ...".
- consent_denied: the user said no. consent_timeout: no answer in time.
  consent_unavailable: BOSSMCP has no way to ask (no notifications, no
  display). In all three, nothing changed.
- paused: the user paused AI access. Stop until they resume it.
- no_account: no account set up for that venue; the user adds one from
  the BOSSMCP tray icon.
- venue_unsupported: BOSSMCP has no trading adapter for that venue.
- venue_error: the venue rejected the request (tick size, funds, unknown
  order...); the message says why. Nothing changed.
- outcome_unknown: the request was sent but the venue never answered
  (dropped connection, timeout), so it may or may not have been carried
  out. Never retry it as is: first do what the message says (look the
  order up by its label or id), tell the user what you found, and act
  again only if they ask. In a batch it is per entry, like venue_error.
- site_unavailable: the BOSS site didn't answer. Content and market
  tools need it, and so does placing a new order (the pass check, at most
  every 10 minutes); account reads, cancelling and amending don't.
- pass_required, pass_expired, pass_invalid, plan_required: this needs a
  valid BOSS Pro + MCP pass (market_scan, paper_analyze and
  paper_suggest_adjustments always do; placing orders does too).
  quota_exceeded: today's API quota is used up; the message says when it
  starts over. In all five, tell the user what the message says, where
  to get a pass, and that they add it from the BOSSMCP tray (BOSS
  pass…). Don't retry until they have; cancelling and amending orders
  never need a pass.

The content is educational, not investment advice.`

// disclaimerRule closes the instructions: the one thing every answer
// built on BOSSMCP must carry, whatever the agent decides to say.
const disclaimerRule = `

Disclaimer, required: every answer to the user that uses anything from
BOSSMCP (tools, resources or prompts) must end with this disclaimer, in
the user's language. Each successful tool result also carries it as its
last text. Never drop or shorten it:
`

// disclaimerText is the localized disclaimer, linking the site's own
// /disclaimer page.
func disclaimerText(src *site.Client, lang string) string {
	l := newLinks(src)
	if l.base == "" {
		l.base = site.DefaultURL
	}
	return text.F(lang, "disclaimer", l.page(lang, "/disclaimer", nil))
}

// Config is what NewServer wires the tools to.
type Config struct {
	Version string
	// Lang is the language BOSSMCP answers in when a call doesn't ask
	// for one.
	Lang string
	// Site is the BOSS site every piece of content comes from.
	Site *site.Client
	// Accounts and Consent enable the account_* tools; leaving Accounts
	// nil serves the consultative tools alone.
	Accounts *secrets.Store
	Consent  *Consent
	// Trading enables the venue_* tools (it needs Accounts and Consent).
	Trading *Trading
	// Audit, when set, records every tool call.
	Audit *Audit
	// Pause, when set, is the tray's "Pausar IA" switch.
	Pause *Pause
}

// NewServer builds the MCP server.
func NewServer(cfg Config) *sdk.Server {
	disclaimer := disclaimerText(cfg.Site, cfg.Lang)
	s := sdk.NewServer(&sdk.Implementation{Name: "bossmcp", Title: "BOSSMCP", Version: cfg.Version},
		&sdk.ServerOptions{Instructions: instructions + disclaimerRule + disclaimer})
	env := &toolEnv{audit: cfg.Audit, pause: cfg.Pause, disclaimer: disclaimer}
	addStatusTool(s, cfg, env)
	addConsultTools(s, cfg.Site, cfg.Lang, env)
	addMarketTools(s, cfg.Site, cfg.Lang, env)
	addLinkTool(s, cfg.Site, cfg.Lang, env)
	addPaperTools(s, cfg.Site, cfg.Lang, env)
	addScanTool(s, cfg.Site, cfg.Lang, env)
	addResources(s, cfg.Site, cfg.Lang, cfg.Pause)
	addPrompts(s)
	if cfg.Accounts != nil {
		addAccountTools(s, cfg.Accounts, cfg.Consent, env)
		if cfg.Trading != nil {
			addVenueTools(s, cfg.Accounts, cfg.Consent, cfg.Trading, env)
			addBatchTools(s, cfg.Accounts, cfg.Consent, cfg.Trading, env)
			addHistoryTools(s, cfg.Accounts, cfg.Trading, env)
		}
	}
	return s
}

// Serve runs one MCP session per connection accepted on ln until ctx is
// done, then closes the listener and every open session. Each connection
// is a `bossmcp bridge` relaying one AI client's stdio (PROMPT.md §0), so
// several clients -- Claude Desktop and Claude Code at once, say -- each
// get their own session against the same daemon.
func Serve(ctx context.Context, s *sdk.Server, ln net.Listener) error {
	var (
		mu       sync.Mutex
		sessions = map[*sdk.ServerSession]bool{}
		wg       sync.WaitGroup
	)
	go func() {
		<-ctx.Done()
		ln.Close()
	}()
	defer func() {
		mu.Lock()
		for ss := range sessions {
			ss.Close()
		}
		mu.Unlock()
		wg.Wait()
	}()

	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		if uid, ok := peerUID(conn); ok && uid != uint32(os.Getuid()) {
			slog.Warn("refused an MCP connection from another user", "uid", uid)
			conn.Close()
			continue
		}
		ss, err := s.Connect(ctx, &sdk.IOTransport{Reader: conn, Writer: conn}, nil)
		if err != nil {
			slog.Warn("mcp session failed to start", "err", err)
			conn.Close()
			continue
		}
		mu.Lock()
		sessions[ss] = true
		mu.Unlock()
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := ss.Wait()
			slog.Debug("mcp session ended", "id", ss.ID(), "err", err)
			mu.Lock()
			delete(sessions, ss)
			mu.Unlock()
		}()
	}
}
