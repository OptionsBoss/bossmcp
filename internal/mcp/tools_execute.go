package mcp

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/trumae/goboss/bossmcp/internal/secrets"
	"github.com/trumae/goboss/bossmcp/internal/venue"
)

// Venue tools (PROMPT.md §5.3). Every one acts through the venue's
// default account only (D1). Reads need no consent; anything that
// changes an order is previewed, approved by the human, then sent -- in
// that order, with the credential fetched from the keychain only once the
// action is otherwise valid.

const (
	CodeNoAccount        ErrorCode = "no_account"
	CodeMainnetDisabled  ErrorCode = "mainnet_disabled"
	CodeVenueUnsupported ErrorCode = "venue_unsupported"
	CodeVenueError       ErrorCode = "venue_error"
)

// Trading wires the venue tools.
type Trading struct {
	// Quotes is where previews get the live book -- the BOSS site's API;
	// nil means previews carry no market comparison.
	Quotes venue.QuoteSource
	// AllowMainnetOrders lifts PROMPT.md §0's testnet-only rule. Reads
	// work on mainnet accounts either way.
	AllowMainnetOrders bool
	// NewClient builds an authenticated client; tests swap in a fake.
	NewClient func(venueName string, network secrets.Network, cred secrets.Credential) (venue.Client, error)
}

type venueIn struct {
	Venue string `json:"venue" jsonschema:"deribit (okx and bybit are not supported yet)"`
}

type placeIn struct {
	Venue       string  `json:"venue" jsonschema:"deribit"`
	Instrument  string  `json:"instrument" jsonschema:"venue instrument name, e.g. BTC-27JUN25-100000-C"`
	Side        string  `json:"side" jsonschema:"buy or sell"`
	Amount      float64 `json:"amount" jsonschema:"order size in the venue's unit; Deribit options: underlying coin, e.g. 0.1 = 0.1 BTC"`
	Price       float64 `json:"price" jsonschema:"limit price in the venue's unit; Deribit BTC/ETH options: coin per coin, e.g. 0.0125 (not USD)"`
	OrderType   string  `json:"order_type,omitempty" jsonschema:"only limit is supported"`
	PostOnly    bool    `json:"post_only,omitempty" jsonschema:"reject instead of taking liquidity; default false"`
	TimeInForce string  `json:"time_in_force,omitempty" jsonschema:"good_til_cancelled (default), good_til_day, fill_or_kill or immediate_or_cancel"`
}

type orderIDIn struct {
	Venue   string `json:"venue" jsonschema:"deribit"`
	OrderID string `json:"order_id"`
}

type amendIn struct {
	Venue    string  `json:"venue" jsonschema:"deribit"`
	OrderID  string  `json:"order_id"`
	Amount   float64 `json:"amount,omitempty" jsonschema:"new size; omit to keep the current one"`
	Price    float64 `json:"price,omitempty" jsonschema:"new limit price in the venue's unit; omit to keep the current one"`
	PostOnly bool    `json:"post_only,omitempty"`
}

type listOrdersIn struct {
	Venue  string `json:"venue" jsonschema:"deribit"`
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

func (t *Trading) open(accounts *secrets.Store, venueName string, mutating bool) (session, error) {
	if !slices.Contains(secrets.Venues, venueName) {
		return session{}, invalidArgument("unknown venue %q: use deribit, okx or bybit", venueName)
	}
	var acc secrets.Account
	found := false
	for _, a := range accounts.Defaults() {
		if a.Venue == venueName {
			acc, found = a, true
		}
	}
	if !found {
		return session{}, &Error{Code: CodeNoAccount, Message: fmt.Sprintf("no %s account is set up in BOSSMCP; the user adds one from the tray icon (Contas…)", venueNames[venueName])}
	}
	if mutating && acc.Network == secrets.Mainnet && !t.AllowMainnetOrders {
		return session{}, &Error{Code: CodeMainnetDisabled, Message: "this BOSSMCP version only sends orders to testnet accounts; the default " + venueNames[venueName] + " account is mainnet"}
	}
	cred, err := secrets.GetCredential(acc.Venue, acc.Name)
	if err != nil {
		return session{}, fmt.Errorf("reading the %s credential from the OS keychain: %w", venueNames[venueName], err)
	}
	c, err := t.NewClient(acc.Venue, acc.Network, cred)
	if errors.Is(err, venue.ErrUnsupported) {
		return session{}, &Error{Code: CodeVenueUnsupported, Message: venueNames[venueName] + " trading is not supported yet; only Deribit is"}
	}
	if err != nil {
		return session{}, err
	}
	return session{acc: acc, client: c}, nil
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

func validNumber(f float64) bool { return f > 0 && !math.IsInf(f, 0) && !math.IsNaN(f) }

func addVenueTools(s *sdk.Server, accounts *secrets.Store, consent *Consent, t *Trading, a *Audit) {
	ro := &sdk.ToolAnnotations{ReadOnlyHint: true}
	mut := &sdk.ToolAnnotations{DestructiveHint: ptr(true), OpenWorldHint: ptr(true)}

	addTool(s, a, &sdk.Tool{Name: "venue_get_positions", Annotations: ro,
		Description: "Open option positions on the venue's default account."},
		func(ctx context.Context, _ *sdk.CallToolRequest, in venueIn) (*sdk.CallToolResult, positionsOut, error) {
			ss, err := t.open(accounts, in.Venue, false)
			if err != nil {
				return nil, positionsOut{}, err
			}
			ps, err := ss.client.Positions(ctx)
			if err != nil {
				return nil, positionsOut{}, venueErr(err)
			}
			return nil, positionsOut{Account: ss.account(), Positions: nonNil(ps)}, nil
		})

	addTool(s, a, &sdk.Tool{Name: "venue_get_balances", Annotations: ro,
		Description: "Per-currency equity, balance, available funds and margin on the venue's default account."},
		func(ctx context.Context, _ *sdk.CallToolRequest, in venueIn) (*sdk.CallToolResult, balancesOut, error) {
			ss, err := t.open(accounts, in.Venue, false)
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

	addTool(s, a, &sdk.Tool{Name: "venue_list_orders", Annotations: ro,
		Description: "Open option orders on the venue's default account."},
		func(ctx context.Context, _ *sdk.CallToolRequest, in listOrdersIn) (*sdk.CallToolResult, ordersOut, error) {
			if in.Status != "" && in.Status != "open" {
				return nil, ordersOut{}, invalidArgument("only status=open is supported")
			}
			ss, err := t.open(accounts, in.Venue, false)
			if err != nil {
				return nil, ordersOut{}, err
			}
			os, err := ss.client.OpenOrders(ctx)
			if err != nil {
				return nil, ordersOut{}, venueErr(err)
			}
			return nil, ordersOut{Account: ss.account(), Orders: nonNil(os)}, nil
		})

	addTool(s, a, &sdk.Tool{Name: "venue_place_order", Annotations: mut,
		Description: "Place a limit order on the venue's default account. The user sees a preview and approves or rejects it in a desktop notification first; nothing is sent without approval. Prices and sizes are in the venue's units (Deribit options: coin, not USD)."},
		func(ctx context.Context, _ *sdk.CallToolRequest, in placeIn) (*sdk.CallToolResult, orderOut, error) {
			if in.OrderType != "" && in.OrderType != "limit" {
				return nil, orderOut{}, invalidArgument("only limit orders are supported")
			}
			if in.Side != string(venue.Buy) && in.Side != string(venue.Sell) {
				return nil, orderOut{}, invalidArgument("side must be buy or sell")
			}
			if !validNumber(in.Amount) || !validNumber(in.Price) {
				return nil, orderOut{}, invalidArgument("amount and price must be positive numbers")
			}
			if in.Instrument == "" || strings.ContainsAny(in.Instrument, " \t\n") {
				return nil, orderOut{}, invalidArgument("instrument must be a venue instrument name")
			}
			if in.TimeInForce != "" && !slices.Contains(venue.TimesInForce, in.TimeInForce) {
				return nil, orderOut{}, invalidArgument("time_in_force must be one of %s", strings.Join(venue.TimesInForce, ", "))
			}
			ss, err := t.open(accounts, in.Venue, true)
			if err != nil {
				return nil, orderOut{}, err
			}
			req := venue.OrderRequest{
				Instrument: in.Instrument, Side: venue.Side(in.Side), Amount: in.Amount, Price: in.Price,
				PostOnly: in.PostOnly, TimeInForce: in.TimeInForce,
			}
			pv := venue.BuildPreview(ctx, t.Quotes, ss.acc.Venue, ss.acc.Network, req, ss.client.PriceUnit(in.Instrument), time.Now())

			d, id := consent.Ask(ctx, orderPrompt(ss.acc, pv, req))
			recordConsent(ctx, d, id)
			if d != DecisionApproved {
				return nil, orderOut{}, decisionError(d)
			}
			// The consent id on the order ties it, on the venue's own side,
			// to its audit.log entry.
			req.Label = "bossmcp-" + id
			o, err := ss.client.PlaceOrder(ctx, req)
			if err != nil {
				return nil, orderOut{}, venueErr(err)
			}
			return nil, orderOut{Account: ss.account(), Order: o, Preview: &pv}, nil
		})

	addTool(s, a, &sdk.Tool{Name: "venue_cancel_order", Annotations: mut,
		Description: "Cancel an open order on the venue's default account, after the user approves it in a desktop notification."},
		func(ctx context.Context, _ *sdk.CallToolRequest, in orderIDIn) (*sdk.CallToolResult, orderOut, error) {
			if in.OrderID == "" {
				return nil, orderOut{}, invalidArgument("order_id is required")
			}
			ss, err := t.open(accounts, in.Venue, true)
			if err != nil {
				return nil, orderOut{}, err
			}
			cur, err := ss.client.GetOrder(ctx, in.OrderID)
			if err != nil {
				return nil, orderOut{}, venueErr(err)
			}
			unit := ss.client.PriceUnit(cur.Instrument)
			d, id := consent.Ask(ctx, Prompt{
				Title: "BOSSMCP: cancelar ordem na " + venueNames[ss.acc.Venue] + " (" + networkLabel(ss.acc.Network) + ")",
				Body:  "Cancelar a ordem " + cur.ID + ": " + describeOrder(cur, unit) + ".\nConta: " + ss.acc.Name,
			})
			recordConsent(ctx, d, id)
			if d != DecisionApproved {
				return nil, orderOut{}, decisionError(d)
			}
			o, err := ss.client.CancelOrder(ctx, in.OrderID)
			if err != nil {
				return nil, orderOut{}, venueErr(err)
			}
			return nil, orderOut{Account: ss.account(), Order: o}, nil
		})

	addTool(s, a, &sdk.Tool{Name: "venue_amend_order", Annotations: mut,
		Description: "Change an open order's size and/or limit price on the venue's default account, after the user approves a preview in a desktop notification."},
		func(ctx context.Context, _ *sdk.CallToolRequest, in amendIn) (*sdk.CallToolResult, orderOut, error) {
			if in.OrderID == "" {
				return nil, orderOut{}, invalidArgument("order_id is required")
			}
			if (in.Amount != 0 && !validNumber(in.Amount)) || (in.Price != 0 && !validNumber(in.Price)) || (in.Amount == 0 && in.Price == 0) {
				return nil, orderOut{}, invalidArgument("give a positive amount and/or price to change")
			}
			ss, err := t.open(accounts, in.Venue, true)
			if err != nil {
				return nil, orderOut{}, err
			}
			cur, err := ss.client.GetOrder(ctx, in.OrderID)
			if err != nil {
				return nil, orderOut{}, venueErr(err)
			}
			amr := venue.AmendRequest{OrderID: cur.ID, Amount: cur.Amount, Price: cur.Price, PostOnly: in.PostOnly}
			if in.Amount != 0 {
				amr.Amount = in.Amount
			}
			if in.Price != 0 {
				amr.Price = in.Price
			}
			unit := ss.client.PriceUnit(cur.Instrument)
			next := venue.OrderRequest{Instrument: cur.Instrument, Side: venue.Side(cur.Side), Amount: amr.Amount, Price: amr.Price, PostOnly: amr.PostOnly}
			pv := venue.BuildPreview(ctx, t.Quotes, ss.acc.Venue, ss.acc.Network, next, unit, time.Now())
			p := orderPrompt(ss.acc, pv, next)
			p.Title = "BOSSMCP: alterar ordem na " + venueNames[ss.acc.Venue] + " (" + networkLabel(ss.acc.Network) + ")"
			p.Body = "Ordem " + cur.ID + " hoje: " + describeOrder(cur, unit) + ".\nPassa a: " +
				fmtAmount(amr.Amount) + " a " + fmtPrice(amr.Price, unit) + ".\n" + marketLine(pv)
			d, id := consent.Ask(ctx, p)
			recordConsent(ctx, d, id)
			if d != DecisionApproved {
				return nil, orderOut{}, decisionError(d)
			}
			o, err := ss.client.AmendOrder(ctx, amr)
			if err != nil {
				return nil, orderOut{}, venueErr(err)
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

// What follows renders the consent prompt. The notification body is short
// (servers truncate); Details, behind the "Detalhes" button, is the full
// preview. Portuguese only until phase 5's i18n (PROMPT.md §0).

func networkLabel(n secrets.Network) string {
	if n == secrets.Mainnet {
		return "MAINNET — dinheiro real"
	}
	return "testnet"
}

func sideLabel(side string) string {
	if side == string(venue.Sell) {
		return "VENDA"
	}
	return "COMPRA"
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

func describeOrder(o venue.Order, unit string) string {
	return fmt.Sprintf("%s %s %s a %s (executado %s)", sideLabel(o.Side), fmtAmount(o.Amount), o.Instrument,
		fmtPrice(o.Price, unit), fmtAmount(o.Filled))
}

func marketLine(pv venue.Preview) string {
	m := pv.Market
	if m == nil {
		return "Sem comparação de preço: " + previewUnavailablePT(pv)
	}
	verb := "pago"
	if pv.Side == venue.Sell {
		verb = "recebido"
	}
	s := fmt.Sprintf("Total estimado %s: %s (prêmio %s + taxa %s)", verb, fmtUSD(m.TotalUSD), fmtUSD(m.PremiumUSD), fmtUSD(m.FeeUSD))
	if pv.Side == venue.Sell {
		s = fmt.Sprintf("Total estimado %s: %s (prêmio %s − taxa %s)", verb, fmtUSD(m.TotalUSD), fmtUSD(m.PremiumUSD), fmtUSD(m.FeeUSD))
	}
	if m.Crosses {
		s += "; executa agora"
	}
	if m.Stale {
		s += ". ATENÇÃO: cotação desatualizada"
	}
	return s
}

func previewUnavailablePT(pv venue.Preview) string {
	switch {
	case pv.Network == string(secrets.Testnet):
		return "ordem em testnet (os dados de mercado do BOSS são da mainnet)."
	case strings.HasPrefix(pv.MarketUnavailable, "could not reach"):
		return "o site do BOSS não respondeu."
	default:
		return "o BOSS não tem cotação deste instrumento agora."
	}
}

func orderPrompt(acc secrets.Account, pv venue.Preview, r venue.OrderRequest) Prompt {
	unit := pv.PriceUnit
	head := fmt.Sprintf("%s %s %s a %s", sideLabel(string(r.Side)), fmtAmount(r.Amount), r.Instrument, fmtPrice(r.Price, unit))
	p := Prompt{
		Title: fmt.Sprintf("BOSSMCP: %s na %s (%s)", sideLabel(string(r.Side)), venueNames[acc.Venue], networkLabel(acc.Network)),
		Body:  head + "\nConta: " + acc.Name + "\n" + marketLine(pv),
	}

	var d strings.Builder
	fmt.Fprintf(&d, "%s\n\n", head)
	fmt.Fprintf(&d, "Corretora: %s\nConta: %s (%s)\n", venueNames[acc.Venue], acc.Name, networkLabel(acc.Network))
	tif := r.TimeInForce
	if tif == "" {
		tif = "good_til_cancelled"
	}
	fmt.Fprintf(&d, "Tipo: limit, %s, post-only %s\n\n", tif, map[bool]string{true: "sim", false: "não"}[r.PostOnly])
	if m := pv.Market; m != nil {
		fmt.Fprintf(&d, "Book (%s): bid %s × %s · ask %s × %s · mid %s\n", m.AsOf.Local().Format("15:04:05"),
			fmtPrice(m.Bid, unit), fmtAmount(m.BidSize), fmtPrice(m.Ask, unit), fmtAmount(m.AskSize), fmtPrice(m.Mid, unit))
		fmt.Fprintf(&d, "Underlying: %s\n", fmtUSD(m.Underlying))
		if m.Crosses {
			fmt.Fprintf(&d, "O limite cruza o book: executa agora a %s", fmtPrice(m.ExpectedFill, unit))
			touch := m.AskSize
			if pv.Side == venue.Sell {
				touch = m.BidSize
			}
			if r.Amount > touch {
				fmt.Fprintf(&d, " (só %s disponível nesse preço; o resto fica no book)", fmtAmount(touch))
			}
			d.WriteString("\n")
		} else {
			d.WriteString("O limite não cruza o book: a ordem fica aguardando execução.\n")
		}
		fmt.Fprintf(&d, "Distância do mid: %s\n%s\n", fmtUSD(m.VsMidUSD), marketLine(pv))
		if m.Stale {
			d.WriteString("ATENÇÃO: a cotação tem mais de 2 minutos — o ingest pode estar parado.\n")
		}
	} else {
		d.WriteString(marketLine(pv) + "\n")
	}
	p.Details = d.String()
	return p
}
