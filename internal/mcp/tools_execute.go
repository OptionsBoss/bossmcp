package mcp

import (
	"context"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/OptionsBoss/bossmcp/internal/secrets"
	"github.com/OptionsBoss/bossmcp/internal/text"
	"github.com/OptionsBoss/bossmcp/internal/venue"
)

// Venue tools (PROMPT.md §5.3). Every one acts through the venue's
// default account only (D1). Reads need no consent; anything that
// changes an order is previewed, approved by the human, then sent -- in
// that order, with the credential fetched from the keychain only once the
// action is otherwise valid.

const (
	CodeNoAccount        ErrorCode = "no_account"
	CodeVenueUnsupported ErrorCode = "venue_unsupported"
	CodeVenueError       ErrorCode = "venue_error"
	CodeOutcomeUnknown   ErrorCode = "outcome_unknown"
)

// Trading wires the venue tools.
type Trading struct {
	// Quotes is where previews get the live book -- the BOSS site's API;
	// nil means previews carry no market comparison.
	Quotes venue.QuoteSource
	// NewClient builds an authenticated client; tests swap in a fake.
	NewClient func(venueName string, network secrets.Network, cred secrets.Credential) (venue.Client, error)
	// NewHistory builds the read-only history reader (venue_get_trades,
	// venue_get_settlements); nil means venue.NewHistory. Tests swap it.
	NewHistory func(venueName string, network secrets.Network, cred secrets.Credential) (venue.History, error)
	// Membership, when set, must pass before a new order goes out
	// (venue_place_order, venue_place_orders). Cancelling and amending
	// never ask: nobody should be unable to get out of a position
	// because a pass ran out.
	Membership *Membership
}

// requirePass is the order tools' first step.
func (t *Trading) requirePass(ctx context.Context) error {
	if t.Membership == nil {
		return nil
	}
	return t.Membership.Check(ctx)
}

type venueIn struct {
	Venue string `json:"venue" jsonschema:"deribit, okx or bybit"`
}

type placeIn struct {
	Venue       string  `json:"venue" jsonschema:"deribit, okx or bybit"`
	Instrument  string  `json:"instrument" jsonschema:"venue option name, e.g. BTC-27JUN25-100000-C (options only: no futures or perpetuals)"`
	Side        string  `json:"side" jsonschema:"buy or sell"`
	Amount      float64 `json:"amount" jsonschema:"order size in the underlying coin on every venue, e.g. 0.1 = 0.1 BTC (OKX's contracts are converted)"`
	Price       float64 `json:"price" jsonschema:"limit price in the market tools' price_unit: coin per coin on Deribit and OKX (e.g. 0.0125 BTC, not USD), USDC or USDT on Bybit"`
	OrderType   string  `json:"order_type,omitempty" jsonschema:"only limit is supported"`
	PostOnly    bool    `json:"post_only,omitempty" jsonschema:"reject instead of taking liquidity; default false"`
	TimeInForce string  `json:"time_in_force,omitempty" jsonschema:"good_til_cancelled (default), good_til_day, fill_or_kill or immediate_or_cancel"`
}

type orderIDIn struct {
	Venue   string `json:"venue" jsonschema:"deribit, okx or bybit"`
	OrderID string `json:"order_id"`
}

type amendIn struct {
	Venue    string  `json:"venue" jsonschema:"deribit, okx or bybit"`
	OrderID  string  `json:"order_id"`
	Amount   float64 `json:"amount,omitempty" jsonschema:"new size; omit to keep the current one"`
	Price    float64 `json:"price,omitempty" jsonschema:"new limit price in the venue's unit; omit to keep the current one"`
	PostOnly *bool   `json:"post_only,omitempty" jsonschema:"omit to keep the order's current post-only setting"`
}

type listOrdersIn struct {
	Venue  string `json:"venue" jsonschema:"deribit, okx or bybit"`
	Status string `json:"status,omitempty" jsonschema:"only open is supported"`
}

type positionsOut struct {
	Account   accountOut       `json:"account"`
	Positions []venue.Position `json:"positions"`
}

type balancesOut struct {
	Account  accountOut      `json:"account"`
	Balances []venue.Balance `json:"balances"`
}

type ordersOut struct {
	Account accountOut    `json:"account"`
	Orders  []venue.Order `json:"orders"`
}

type orderOut struct {
	Account accountOut     `json:"account"`
	Order   venue.Order    `json:"order"`
	Preview *venue.Preview `json:"preview,omitempty"`
}

// session is one resolved, authenticated tool call: the venue's default
// account and a client for it.
type session struct {
	acc    secrets.Account
	client venue.Client
}

func (s session) account() accountOut {
	return accountOut{Venue: s.acc.Venue, AccountName: s.acc.Name, Network: string(s.acc.Network)}
}

func (t *Trading) open(accounts *secrets.Store, venueName string) (session, error) {
	acc, cred, err := t.resolve(accounts, venueName)
	if err != nil {
		return session{}, err
	}
	c, err := t.NewClient(acc.Venue, acc.Network, cred)
	if errors.Is(err, venue.ErrUnsupported) {
		return session{}, &Error{Code: CodeVenueUnsupported, Message: venueNames[venueName] + " trading is not supported"}
	}
	if err != nil {
		return session{}, err
	}
	return session{acc: acc, client: c}, nil
}

// resolve is open's first half: the venue's default account and its
// credential from the keychain, fetched only once the call is otherwise
// valid.
func (t *Trading) resolve(accounts *secrets.Store, venueName string) (secrets.Account, secrets.Credential, error) {
	if !slices.Contains(secrets.Venues, venueName) {
		return secrets.Account{}, secrets.Credential{}, invalidArgument("unknown venue %q: use deribit, okx or bybit", venueName)
	}
	var acc secrets.Account
	found := false
	for _, a := range accounts.Defaults() {
		if a.Venue == venueName {
			acc, found = a, true
		}
	}
	if !found {
		return secrets.Account{}, secrets.Credential{}, &Error{Code: CodeNoAccount, Message: fmt.Sprintf("no %s account is set up in BOSSMCP; the user adds one from the tray icon (Contas…)", venueNames[venueName])}
	}
	cred, err := secrets.GetCredential(acc.Venue, acc.Name)
	if err != nil {
		return secrets.Account{}, secrets.Credential{}, fmt.Errorf("reading the %s credential from the OS keychain: %w", venueNames[venueName], err)
	}
	return acc, cred, nil
}

// venueErr turns a venue's rejection into a structured tool error the AI
// can act on (wrong tick size, not enough funds, unknown order...).
func venueErr(err error) error {
	var ve *venue.Error
	if errors.As(err, &ve) {
		return &Error{Code: CodeVenueError, Message: ve.Error()}
	}
	return err
}

// actionErr is venueErr for a call that changes something: when the venue
// never answered, the outcome is unknown, and check tells the agent how
// to find out before doing anything else.
func actionErr(err error, check string) error {
	var ue *venue.UncertainError
	if errors.As(err, &ue) {
		return &Error{Code: CodeOutcomeUnknown, Message: ue.Error() + ". " + check}
	}
	return venueErr(err)
}

// approvedContext is ctx past the point of no return: the AI client going
// away mid-request would cut the connection with the order on its way,
// leaving nobody knowing whether it went in. The venue clients' own
// timeouts still bound the call.
func approvedContext(ctx context.Context) context.Context { return context.WithoutCancel(ctx) }

func checkPlaced(label string) string {
	return fmt.Sprintf("Before anything else, look for label %s in venue_list_orders (still open) and venue_get_trades (filled), and tell the user what you find; don't place it again unless they ask.", label)
}

func checkOrder(id string) string {
	return fmt.Sprintf("Before anything else, look up order %s with venue_list_orders and tell the user what you find; don't repeat the action unless they ask.", id)
}

// requireOption refuses to amend an order on something other than an
// option: its size and price would be in units the tool doesn't speak.
func requireOption(o venue.Order) error {
	if !venue.IsOption(o.Instrument) {
		return invalidArgument("order %s is on %s, not an option; BOSSMCP only amends option orders (cancelling works for any order)", o.ID, o.Instrument)
	}
	return nil
}

// amendPostOnly is the post-only setting an amendment sends: the order's
// own unless the call asks for another.
func amendPostOnly(cur venue.Order, asked *bool) bool {
	if asked != nil {
		return *asked
	}
	return cur.PostOnly
}

// precheck asks the venue's adapter, where it can tell, whether the venue
// would take r -- before the user is asked anything.
func precheck(ctx context.Context, ss session, r venue.OrderRequest) error {
	pc, ok := ss.client.(venue.Prechecker)
	if !ok {
		return nil
	}
	err := pc.Precheck(ctx, r)
	var ve *venue.Error
	if errors.As(err, &ve) {
		return invalidArgument("%s", ve.Message)
	}
	return err
}

// checkPostOnlyChange refuses, before anyone is asked, an amendment that
// turns post-only on or off where the venue can't do that.
func checkPostOnlyChange(venueName string, cur venue.Order, postOnly bool) error {
	if cur.PostOnly != postOnly && !venue.AmendsPostOnly(venueName) {
		return invalidArgument("%s can't turn post-only on or off in an open order (%s); leave post_only out, or cancel the order and place a new one", venueNames[venueName], cur.ID)
	}
	return nil
}

// postOnlyChange is the prompt's note when an amendment turns post-only
// on or off, "" when it stays as it was.
func postOnlyChange(lang string, was, now bool) string {
	if was == now {
		return ""
	}
	yn := func(b bool) string {
		if b {
			return text.T(lang, "yes")
		}
		return text.T(lang, "no")
	}
	return text.F(lang, "amend.postOnly", yn(was), yn(now))
}

// validateLeg is the check every new order gets, alone or in a batch,
// before anyone is asked anything.
func validateLeg(instrument, side string, amount, price float64, tif string) *Error {
	if side != string(venue.Buy) && side != string(venue.Sell) {
		return invalidArgument("side must be buy or sell")
	}
	if !validNumber(amount) || !validNumber(price) {
		return invalidArgument("amount and price must be positive numbers")
	}
	if !instrumentName.MatchString(instrument) {
		return invalidArgument("instrument must be a venue instrument name")
	}
	if !venue.IsOption(instrument) {
		return invalidArgument("%s is not an option; BOSSMCP only trades options (no futures or perpetuals)", instrument)
	}
	if tif != "" && !slices.Contains(venue.TimesInForce, tif) {
		return invalidArgument("time_in_force must be one of %s", strings.Join(venue.TimesInForce, ", "))
	}
	return nil
}

// instrumentName is every character the venues' option names use. The name
// goes into the consent prompt, where some notification servers read
// markup, so nothing else gets that far.
var instrumentName = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)

func validNumber(f float64) bool { return f > 0 && !math.IsInf(f, 0) && !math.IsNaN(f) }

type edits = map[string]func(*jsonschema.Schema)

var venueEnum = oneOf(secrets.Venues...)

func addVenueTools(s *sdk.Server, accounts *secrets.Store, consent *Consent, t *Trading, env *toolEnv) {
	ro := &sdk.ToolAnnotations{ReadOnlyHint: true}
	mut := &sdk.ToolAnnotations{DestructiveHint: ptr(true), OpenWorldHint: ptr(true)}

	addTool(s, env, &sdk.Tool{Name: "venue_get_positions", Annotations: ro,
		InputSchema: schemaFor[venueIn](edits{"venue": venueEnum}),
		Description: "Open option positions on the venue's default account."},
		func(ctx context.Context, _ *sdk.CallToolRequest, in venueIn) (*sdk.CallToolResult, positionsOut, error) {
			ss, err := t.open(accounts, in.Venue)
			if err != nil {
				return nil, positionsOut{}, err
			}
			ps, err := ss.client.Positions(ctx)
			if err != nil {
				return nil, positionsOut{}, venueErr(err)
			}
			return nil, positionsOut{Account: ss.account(), Positions: nonNil(ps)}, nil
		})

	addTool(s, env, &sdk.Tool{Name: "venue_get_balances", Annotations: ro,
		InputSchema: schemaFor[venueIn](edits{"venue": venueEnum}),
		Description: "Per-currency equity, balance, available funds and margin on the venue's default account."},
		func(ctx context.Context, _ *sdk.CallToolRequest, in venueIn) (*sdk.CallToolResult, balancesOut, error) {
			ss, err := t.open(accounts, in.Venue)
			if err != nil {
				return nil, balancesOut{}, err
			}
			bs, err := ss.client.Balances(ctx)
			if err != nil {
				return nil, balancesOut{}, venueErr(err)
			}
			// Venues report every currency they list, mostly empty; only
			// the ones holding something are worth the AI's attention.
			held := []venue.Balance{}
			for _, b := range bs {
				if b.Equity != 0 || b.Balance != 0 || b.InitialMargin != 0 {
					held = append(held, b)
				}
			}
			return nil, balancesOut{Account: ss.account(), Balances: held}, nil
		})

	addTool(s, env, &sdk.Tool{Name: "venue_list_orders", Annotations: ro,
		InputSchema: schemaFor[listOrdersIn](edits{"venue": venueEnum, "status": oneOf("open")}),
		Description: "Open option orders on the venue's default account."},
		func(ctx context.Context, _ *sdk.CallToolRequest, in listOrdersIn) (*sdk.CallToolResult, ordersOut, error) {
			if in.Status != "" && in.Status != "open" {
				return nil, ordersOut{}, invalidArgument("only status=open is supported")
			}
			ss, err := t.open(accounts, in.Venue)
			if err != nil {
				return nil, ordersOut{}, err
			}
			os, err := ss.client.OpenOrders(ctx)
			if err != nil {
				return nil, ordersOut{}, venueErr(err)
			}
			return nil, ordersOut{Account: ss.account(), Orders: nonNil(os)}, nil
		})

	addTool(s, env, &sdk.Tool{Name: "venue_place_order", Annotations: mut,
		InputSchema: schemaFor[placeIn](edits{
			"venue": venueEnum, "side": oneOf("buy", "sell"), "order_type": oneOf("limit"),
			"time_in_force": oneOf(venue.TimesInForce...), "amount": positive, "price": positive,
		}),
		Description: "Place a limit order on an option on the venue's default account. The user sees a preview and approves or rejects it in a desktop notification first; nothing is sent without approval. Sizes are in the underlying coin; prices in the market tools' price_unit (Deribit and OKX: coin, not USD; Bybit: USDC/USDT)."},
		func(ctx context.Context, _ *sdk.CallToolRequest, in placeIn) (*sdk.CallToolResult, orderOut, error) {
			if in.OrderType != "" && in.OrderType != "limit" {
				return nil, orderOut{}, invalidArgument("only limit orders are supported")
			}
			if err := validateLeg(in.Instrument, in.Side, in.Amount, in.Price, in.TimeInForce); err != nil {
				return nil, orderOut{}, err
			}
			if err := t.requirePass(ctx); err != nil {
				return nil, orderOut{}, err
			}
			ss, err := t.open(accounts, in.Venue)
			if err != nil {
				return nil, orderOut{}, err
			}
			req := venue.OrderRequest{
				Instrument: in.Instrument, Side: venue.Side(in.Side), Amount: in.Amount, Price: in.Price,
				PostOnly: in.PostOnly, TimeInForce: in.TimeInForce,
			}
			if err := venue.CheckOrder(in.Venue, req); err != nil {
				return nil, orderOut{}, invalidArgument("%s", err)
			}
			if err := precheck(ctx, ss, req); err != nil {
				return nil, orderOut{}, err
			}
			pv := venue.BuildPreview(ctx, t.Quotes, ss.acc.Venue, ss.acc.Network, req, ss.client.PriceUnit(in.Instrument), time.Now())

			d, id := consent.Ask(ctx, orderPrompt(consent.Lang, ss.acc, pv, req))
			recordConsent(ctx, d, id)
			if d != DecisionApproved {
				return nil, orderOut{}, decisionError(d)
			}
			// The consent id on the order ties it, on the venue's own side,
			// to its audit.log entry.
			req.Label = venue.OrderLabel(id, 0)
			ctx = approvedContext(ctx)
			o, err := ss.client.PlaceOrder(ctx, req)
			if err != nil {
				return nil, orderOut{}, actionErr(err, checkPlaced(req.Label))
			}
			return nil, orderOut{Account: ss.account(), Order: o, Preview: &pv}, nil
		})

	addTool(s, env, &sdk.Tool{Name: "venue_cancel_order", Annotations: mut,
		InputSchema: schemaFor[orderIDIn](edits{"venue": venueEnum}),
		Description: "Cancel an open order on the venue's default account, after the user approves it in a desktop notification."},
		func(ctx context.Context, _ *sdk.CallToolRequest, in orderIDIn) (*sdk.CallToolResult, orderOut, error) {
			if in.OrderID == "" {
				return nil, orderOut{}, invalidArgument("order_id is required")
			}
			ss, err := t.open(accounts, in.Venue)
			if err != nil {
				return nil, orderOut{}, err
			}
			cur, err := ss.client.GetOrder(ctx, in.OrderID)
			if err != nil {
				return nil, orderOut{}, venueErr(err)
			}
			unit, lang := ss.client.PriceUnit(cur.Instrument), consent.Lang
			d, id := consent.Ask(ctx, Prompt{
				Title: text.F(lang, "cancel.title", venueNames[ss.acc.Venue], networkLabel(lang, ss.acc.Network)),
				Body:  text.F(lang, "cancel.body", cur.ID, describeOrder(lang, cur, unit), ss.acc.Name),
			})
			recordConsent(ctx, d, id)
			if d != DecisionApproved {
				return nil, orderOut{}, decisionError(d)
			}
			ctx = approvedContext(ctx)
			o, err := ss.client.CancelOrder(ctx, in.OrderID)
			if err != nil {
				return nil, orderOut{}, actionErr(err, checkOrder(in.OrderID))
			}
			return nil, orderOut{Account: ss.account(), Order: o}, nil
		})

	addTool(s, env, &sdk.Tool{Name: "venue_amend_order", Annotations: mut,
		InputSchema: schemaFor[amendIn](edits{"venue": venueEnum, "amount": positive, "price": positive}),
		Description: "Change an open order's size and/or limit price on the venue's default account, after the user approves a preview in a desktop notification."},
		func(ctx context.Context, _ *sdk.CallToolRequest, in amendIn) (*sdk.CallToolResult, orderOut, error) {
			if in.OrderID == "" {
				return nil, orderOut{}, invalidArgument("order_id is required")
			}
			if (in.Amount != 0 && !validNumber(in.Amount)) || (in.Price != 0 && !validNumber(in.Price)) || (in.Amount == 0 && in.Price == 0) {
				return nil, orderOut{}, invalidArgument("give a positive amount and/or price to change")
			}
			ss, err := t.open(accounts, in.Venue)
			if err != nil {
				return nil, orderOut{}, err
			}
			cur, err := ss.client.GetOrder(ctx, in.OrderID)
			if err != nil {
				return nil, orderOut{}, venueErr(err)
			}
			if err := requireOption(cur); err != nil {
				return nil, orderOut{}, err
			}
			amr := venue.AmendRequest{OrderID: cur.ID, Amount: cur.Amount, Price: cur.Price, PostOnly: amendPostOnly(cur, in.PostOnly)}
			if err := checkPostOnlyChange(ss.acc.Venue, cur, amr.PostOnly); err != nil {
				return nil, orderOut{}, err
			}
			if in.Amount != 0 {
				amr.Amount = in.Amount
			}
			if in.Price != 0 {
				amr.Price = in.Price
			}
			unit, lang := ss.client.PriceUnit(cur.Instrument), consent.Lang
			next := venue.OrderRequest{Instrument: cur.Instrument, Side: venue.Side(cur.Side), Amount: amr.Amount, Price: amr.Price, PostOnly: amr.PostOnly}
			if err := precheck(ctx, ss, next); err != nil {
				return nil, orderOut{}, err
			}
			pv := venue.BuildPreview(ctx, t.Quotes, ss.acc.Venue, ss.acc.Network, next, unit, time.Now())
			p := orderPrompt(lang, ss.acc, pv, next)
			p.Title = text.F(lang, "amend.title", venueNames[ss.acc.Venue], networkLabel(lang, ss.acc.Network))
			p.Body = text.F(lang, "amend.body", cur.ID, describeOrder(lang, cur, unit), fmtAmount(amr.Amount),
				fmtPrice(amr.Price, unit), marketLine(lang, pv))
			if c := postOnlyChange(lang, cur.PostOnly, amr.PostOnly); c != "" {
				p.Body += "\n" + c
			}
			d, id := consent.Ask(ctx, p)
			recordConsent(ctx, d, id)
			if d != DecisionApproved {
				return nil, orderOut{}, decisionError(d)
			}
			ctx = approvedContext(ctx)
			o, err := ss.client.AmendOrder(ctx, amr)
			if err != nil {
				return nil, orderOut{}, actionErr(err, checkOrder(amr.OrderID))
			}
			return nil, orderOut{Account: ss.account(), Order: o, Preview: &pv}, nil
		})
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

// What follows renders the consent prompt, in the language of BOSSMCP's
// UI (Consent.Lang). The notification body is short (servers truncate);
// Details, behind the "Detalhes" button, is the full preview.

func networkLabel(lang string, n secrets.Network) string {
	if n == secrets.Mainnet {
		return text.T(lang, "net.mainnet")
	}
	return text.T(lang, "net.testnet")
}

func sideLabel(lang, side string) string {
	if side == string(venue.Sell) {
		return text.T(lang, "side.sell")
	}
	return text.T(lang, "side.buy")
}

func fmtAmount(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }

func fmtPrice(f float64, unit string) string { return strconv.FormatFloat(f, 'f', -1, 64) + " " + unit }

func fmtUSD(f float64) string {
	sign := ""
	if f < 0 {
		sign, f = "-", -f
	}
	return sign + "$" + strconv.FormatFloat(f, 'f', 2, 64)
}

func describeOrder(lang string, o venue.Order, unit string) string {
	return text.F(lang, "order.describe", sideLabel(lang, o.Side), fmtAmount(o.Amount), o.Instrument,
		fmtPrice(o.Price, unit), fmtAmount(o.Filled))
}

func marketLine(lang string, pv venue.Preview) string {
	m := pv.Market
	if m == nil {
		return text.F(lang, "market.none", previewUnavailable(lang, pv))
	}
	key := "market.buy"
	if pv.Side == venue.Sell {
		key = "market.sell"
	}
	s := text.F(lang, key, fmtUSD(m.TotalUSD), fmtUSD(m.PremiumUSD), fmtUSD(m.FeeUSD))
	if m.Crosses {
		s += text.T(lang, "market.crosses")
		if worstDiffers(m.WorstTotalUSD, m.TotalUSD) {
			s += text.F(lang, "market.worst", fmtUSD(m.WorstTotalUSD))
		}
	}
	if m.Stale {
		s += text.T(lang, "market.stale")
	}
	return s
}

// worstDiffers reports whether filling at the limit is worth a line of its
// own: not when it would print the same amount.
func worstDiffers(worst, expected float64) bool { return fmtUSD(worst) != fmtUSD(expected) }

func previewUnavailable(lang string, pv venue.Preview) string {
	switch {
	case pv.Network == string(secrets.Testnet):
		return text.T(lang, "market.testnet")
	case strings.HasPrefix(pv.MarketUnavailable, "could not reach"):
		return text.T(lang, "market.siteDown")
	default:
		return text.T(lang, "market.noQuote")
	}
}

func orderPrompt(lang string, acc secrets.Account, pv venue.Preview, r venue.OrderRequest) Prompt {
	unit := pv.PriceUnit
	side := sideLabel(lang, string(r.Side))
	head := text.F(lang, "order.head", side, fmtAmount(r.Amount), r.Instrument, fmtPrice(r.Price, unit))
	p := Prompt{
		Title: text.F(lang, "order.title", side, venueNames[acc.Venue], networkLabel(lang, acc.Network)),
		Body:  head + "\n" + text.F(lang, "order.account", acc.Name) + "\n" + marketLine(lang, pv),
	}

	var d strings.Builder
	fmt.Fprintf(&d, "%s\n\n", head)
	fmt.Fprintf(&d, "%s\n%s\n", text.F(lang, "details.venue", venueNames[acc.Venue]),
		text.F(lang, "details.account", acc.Name, networkLabel(lang, acc.Network)))
	tif := r.TimeInForce
	if tif == "" {
		tif = "good_til_cancelled"
	}
	postOnly := text.T(lang, "no")
	if r.PostOnly {
		postOnly = text.T(lang, "yes")
	}
	fmt.Fprintf(&d, "%s\n\n", text.F(lang, "details.type", tif, postOnly))
	if m := pv.Market; m != nil {
		d.WriteString(text.F(lang, "details.book", m.AsOf.Local().Format("15:04:05"),
			fmtPrice(m.Bid, unit), fmtAmount(m.BidSize), fmtPrice(m.Ask, unit), fmtAmount(m.AskSize), fmtPrice(m.Mid, unit)) + "\n")
		d.WriteString(text.F(lang, "details.under", fmtUSD(m.Underlying)) + "\n")
		if m.Crosses {
			d.WriteString(text.F(lang, "details.crosses", fmtPrice(m.ExpectedFill, unit)))
			touch := m.AskSize
			if pv.Side == venue.Sell {
				touch = m.BidSize
			}
			if r.Amount > touch {
				d.WriteString(text.F(lang, "details.partial", fmtAmount(touch)))
			}
			d.WriteString("\n")
		} else {
			d.WriteString(text.T(lang, "details.rests") + "\n")
		}
		d.WriteString(text.F(lang, "details.vsMid", fmtUSD(m.VsMidUSD)) + "\n" + marketLine(lang, pv) + "\n")
		if m.Stale {
			d.WriteString(text.T(lang, "details.stale") + "\n")
		}
	} else {
		d.WriteString(marketLine(lang, pv) + "\n")
	}
	p.Details = d.String()
	return p
}
