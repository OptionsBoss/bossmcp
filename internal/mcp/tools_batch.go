package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/OptionsBoss/bossmcp/internal/secrets"
	"github.com/OptionsBoss/bossmcp/internal/text"
	"github.com/OptionsBoss/bossmcp/internal/venue"
)

// Batch tools: venue_place_orders, venue_cancel_orders and
// venue_amend_orders. One prompt shows a closed list of actions in full
// and one Approve covers exactly that list -- never an open-ended "approve
// all": nothing can be added after the user has seen it, and every
// unanswered, dismissed or rejected prompt sends none of them. The venues
// have no atomic multi-order call, so after approval the actions go out one
// by one, in the order given; a failure is reported per action and never
// undone on its own.

// MaxBatch is the most actions one batch may carry.
const MaxBatch = 8

const (
	onErrorStop     = "stop"
	onErrorContinue = "continue"
)

type legIn struct {
	Instrument  string  `json:"instrument" jsonschema:"venue option name, e.g. BTC-27JUN25-100000-C (options only: no futures or perpetuals)"`
	Side        string  `json:"side" jsonschema:"buy or sell"`
	Amount      float64 `json:"amount" jsonschema:"order size in the underlying coin on every venue, e.g. 0.1 = 0.1 BTC (OKX's contracts are converted)"`
	Price       float64 `json:"price" jsonschema:"limit price in the market tools' price_unit: coin per coin on Deribit and OKX (e.g. 0.0125 BTC, not USD), USDC or USDT on Bybit"`
	PostOnly    bool    `json:"post_only,omitempty" jsonschema:"reject instead of taking liquidity; default false"`
	TimeInForce string  `json:"time_in_force,omitempty" jsonschema:"good_til_cancelled (default), good_til_day, fill_or_kill or immediate_or_cancel"`
}

type placeBatchIn struct {
	Venue   string  `json:"venue" jsonschema:"deribit, okx or bybit"`
	Orders  []legIn `json:"orders" jsonschema:"the limit orders to place, in the order they are sent; the user approves them all at once"`
	OnError string  `json:"on_error,omitempty" jsonschema:"stop (default): after a venue rejection, send no further orders; continue: send the rest anyway"`
}

type cancelBatchIn struct {
	Venue    string   `json:"venue" jsonschema:"deribit, okx or bybit"`
	OrderIDs []string `json:"order_ids" jsonschema:"open orders to cancel; the user approves them all at once"`
	OnError  string   `json:"on_error,omitempty" jsonschema:"stop (default) or continue"`
}

type amendLegIn struct {
	OrderID  string  `json:"order_id"`
	Amount   float64 `json:"amount,omitempty" jsonschema:"new size; omit to keep the current one"`
	Price    float64 `json:"price,omitempty" jsonschema:"new limit price in the venue's unit; omit to keep the current one"`
	PostOnly *bool   `json:"post_only,omitempty" jsonschema:"omit to keep the order's current post-only setting"`
}

type amendBatchIn struct {
	Venue      string       `json:"venue" jsonschema:"deribit, okx or bybit"`
	Amendments []amendLegIn `json:"amendments" jsonschema:"changes to open orders; the user approves them all at once"`
	OnError    string       `json:"on_error,omitempty" jsonschema:"stop (default) or continue"`
}

// batchLegOut is what happened to one action of a batch.
type batchLegOut struct {
	Index   int            `json:"index"`
	OK      bool           `json:"ok"`
	Order   *venue.Order   `json:"order,omitempty"`
	Preview *venue.Preview `json:"preview,omitempty"`
	Error   *Error         `json:"error,omitempty"`
	// Skipped: not attempted, because an earlier action failed (on_error=stop).
	Skipped bool `json:"skipped,omitempty"`
}

type batchOut struct {
	Account   accountOut `json:"account"`
	ConsentID string     `json:"consent_id"`
	// Status is complete (every action done), partial (some done, some
	// not: the done ones stay done), none_sent, or unknown (none confirmed,
	// but at least one may have gone in: outcome_unknown).
	Status  string        `json:"status"`
	Results []batchLegOut `json:"results"`
}

func batchEdits(listField string, minItems, maxItems int, item edits, extra edits) edits {
	e := edits{
		"venue":    venueEnum,
		"on_error": oneOf(onErrorStop, onErrorContinue),
		listField: func(s *jsonschema.Schema) {
			s.MinItems, s.MaxItems = &minItems, &maxItems
			for name, edit := range item {
				p, ok := s.Items.Properties[name]
				if !ok {
					panic(fmt.Sprintf("batchEdits: no item property %q", name))
				}
				edit(p)
			}
		},
	}
	for k, v := range extra {
		e[k] = v
	}
	return e
}

func checkOnError(v string) error {
	if v != "" && v != onErrorStop && v != onErrorContinue {
		return invalidArgument("on_error must be %s or %s", onErrorStop, onErrorContinue)
	}
	return nil
}

func checkBatchSize(n int, what string) error {
	if n < 1 || n > MaxBatch {
		return invalidArgument("%s must hold between 1 and %d entries", what, MaxBatch)
	}
	return nil
}

// batchRun is the common tail of the three tools: ask once, then do each
// action in order.
type batchRun struct {
	ss      session
	consent *Consent
	env     *toolEnv
	tool    string
	onError string
	n       int
	// params is each action's input, for its audit line.
	params func(i int) any
	// do performs action i; label is the order label for new orders.
	do func(ctx context.Context, i int, label string) batchLegOut
}

func (b batchRun) run(ctx context.Context, p Prompt) (batchOut, error) {
	d, id := b.consent.Ask(ctx, p)
	recordConsent(ctx, d, id)
	if d != DecisionApproved {
		return batchOut{}, decisionError(d)
	}
	out := batchOut{Account: b.ss.account(), ConsentID: id, Results: make([]batchLegOut, 0, b.n)}
	ctx = approvedContext(ctx)
	stopped := false
	sent, unknown := 0, 0
	for i := 0; i < b.n; i++ {
		if stopped {
			out.Results = append(out.Results, batchLegOut{Index: i, Skipped: true})
			continue
		}
		r := b.do(ctx, i, venue.OrderLabel(id, i+1))
		r.Index = i
		out.Results = append(out.Results, r)
		b.logLeg(i, id, r)
		if r.OK {
			sent++
			continue
		}
		if r.Error != nil && r.Error.Code == CodeOutcomeUnknown {
			unknown++
		}
		if b.onError != onErrorContinue {
			stopped = true
		}
	}
	switch {
	case sent == b.n:
		out.Status = "complete"
	case sent == 0 && unknown > 0:
		out.Status = "unknown"
	case sent == 0:
		out.Status = "none_sent"
	default:
		out.Status = "partial"
	}
	return out, nil
}

// logLeg writes one audit line per action sent, next to the call's own,
// tied to it by the consent id.
func (b batchRun) logLeg(i int, id string, r batchLegOut) {
	if b.env == nil || b.env.audit == nil {
		return
	}
	params, _ := json.Marshal(map[string]any{"venue": b.ss.acc.Venue, "index": i, "action": b.params(i)})
	e := AuditEntry{TS: time.Now().UTC(), Action: b.tool + ".leg", Params: params, Decision: DecisionApproved, ConsentID: id}
	if r.Error != nil {
		e.Reason = string(r.Error.Code)
	}
	if err := b.env.audit.log(e); err != nil {
		slog.Error("writing audit log", "err", err)
	}
}

// legError turns whatever an action returned into the per-action error;
// check is what to look up when the outcome is unknown.
func legError(err error, check string) *Error {
	switch e := actionErr(err, check).(type) {
	case *Error:
		return e
	default:
		return &Error{Code: CodeVenueError, Message: err.Error()}
	}
}

func addBatchTools(s *sdk.Server, accounts *secrets.Store, consent *Consent, t *Trading, env *toolEnv) {
	mut := &sdk.ToolAnnotations{DestructiveHint: ptr(true), OpenWorldHint: ptr(true)}
	limits := fmt.Sprintf("1 to %d entries, all approved at once by one click on a desktop notification that lists every one of them; nothing is sent without it, and nothing outside the list can be added to that approval. They are then sent one by one, in order; the venues have no atomic batch, so some may succeed and some fail: read each entry of results, and never retry or undo on your own.", MaxBatch)

	addTool(s, env, &sdk.Tool{Name: "venue_place_orders", Annotations: mut,
		InputSchema: schemaFor[placeBatchIn](batchEdits("orders", 1, MaxBatch, edits{
			"side": oneOf("buy", "sell"), "time_in_force": oneOf(venue.TimesInForce...), "amount": positive, "price": positive,
		}, nil)),
		Description: "Place several limit orders on options, e.g. every leg of an options structure, on the venue's default account: " + limits + " Sizes are in the underlying coin; prices in the market tools' price_unit (Deribit and OKX: coin, not USD; Bybit: USDC/USDT)."},
		func(ctx context.Context, _ *sdk.CallToolRequest, in placeBatchIn) (*sdk.CallToolResult, batchOut, error) {
			if err := checkBatchSize(len(in.Orders), "orders"); err != nil {
				return nil, batchOut{}, err
			}
			if err := checkOnError(in.OnError); err != nil {
				return nil, batchOut{}, err
			}
			reqs := make([]venue.OrderRequest, len(in.Orders))
			for i, o := range in.Orders {
				if err := validateLeg(o.Instrument, o.Side, o.Amount, o.Price, o.TimeInForce); err != nil {
					return nil, batchOut{}, invalidArgument("orders[%d]: %s", i, err.Message)
				}
				reqs[i] = venue.OrderRequest{Instrument: o.Instrument, Side: venue.Side(o.Side), Amount: o.Amount,
					Price: o.Price, PostOnly: o.PostOnly, TimeInForce: o.TimeInForce}
				if err := venue.CheckOrder(in.Venue, reqs[i]); err != nil {
					return nil, batchOut{}, invalidArgument("orders[%d]: %s", i, err)
				}
			}
			if err := t.requirePass(ctx); err != nil {
				return nil, batchOut{}, err
			}
			ss, err := t.open(accounts, in.Venue)
			if err != nil {
				return nil, batchOut{}, err
			}
			for i, r := range reqs {
				if err := precheck(ctx, ss, r); err != nil {
					if e, ok := err.(*Error); ok {
						return nil, batchOut{}, invalidArgument("orders[%d]: %s", i, e.Message)
					}
					return nil, batchOut{}, err
				}
			}
			now := time.Now()
			pvs := make([]venue.Preview, len(reqs))
			var wg sync.WaitGroup
			for i := range reqs {
				wg.Add(1)
				go func() {
					defer wg.Done()
					pvs[i] = venue.BuildPreview(ctx, t.Quotes, ss.acc.Venue, ss.acc.Network, reqs[i], ss.client.PriceUnit(reqs[i].Instrument), now)
				}()
			}
			wg.Wait()

			b := batchRun{ss: ss, consent: consent, env: env, tool: "venue_place_orders", onError: in.OnError, n: len(reqs),
				params: func(i int) any { return in.Orders[i] },
				do: func(ctx context.Context, i int, label string) batchLegOut {
					req := reqs[i]
					req.Label = label
					o, err := ss.client.PlaceOrder(ctx, req)
					if err != nil {
						return batchLegOut{Error: legError(err, checkPlaced(label))}
					}
					return batchLegOut{OK: true, Order: &o, Preview: &pvs[i]}
				}}
			out, err := b.run(ctx, placeBatchPrompt(consent.Lang, ss.acc, pvs, reqs))
			return nil, out, err
		})

	addTool(s, env, &sdk.Tool{Name: "venue_cancel_orders", Annotations: mut,
		InputSchema: schemaFor[cancelBatchIn](batchEdits("order_ids", 1, MaxBatch, nil, nil)),
		Description: "Cancel several open orders on the venue's default account: " + limits},
		func(ctx context.Context, _ *sdk.CallToolRequest, in cancelBatchIn) (*sdk.CallToolResult, batchOut, error) {
			if err := checkBatchSize(len(in.OrderIDs), "order_ids"); err != nil {
				return nil, batchOut{}, err
			}
			if err := checkOnError(in.OnError); err != nil {
				return nil, batchOut{}, err
			}
			for i, id := range in.OrderIDs {
				if id == "" {
					return nil, batchOut{}, invalidArgument("order_ids[%d] is empty", i)
				}
				if slices.Index(in.OrderIDs, id) != i {
					return nil, batchOut{}, invalidArgument("order_ids[%d]: %s is listed twice", i, id)
				}
			}
			ss, err := t.open(accounts, in.Venue)
			if err != nil {
				return nil, batchOut{}, err
			}
			cur, err := currentOrders(ctx, ss, in.OrderIDs)
			if err != nil {
				return nil, batchOut{}, err
			}
			lang := consent.Lang
			var body strings.Builder
			for i, o := range cur {
				fmt.Fprintf(&body, "%d. %s\n", i+1, text.F(lang, "batch.cancel.line", o.ID, describeOrder(lang, o, ss.client.PriceUnit(o.Instrument))))
			}
			body.WriteString(text.F(lang, "order.account", ss.acc.Name))
			p := Prompt{
				Title: text.F(lang, "batch.cancel.title", len(cur), venueNames[ss.acc.Venue], networkLabel(lang, ss.acc.Network)),
				Body:  body.String(),
			}
			b := batchRun{ss: ss, consent: consent, env: env, tool: "venue_cancel_orders", onError: in.OnError, n: len(cur),
				params: func(i int) any { return map[string]string{"order_id": in.OrderIDs[i]} },
				do: func(ctx context.Context, i int, _ string) batchLegOut {
					o, err := ss.client.CancelOrder(ctx, in.OrderIDs[i])
					if err != nil {
						return batchLegOut{Error: legError(err, checkOrder(in.OrderIDs[i]))}
					}
					return batchLegOut{OK: true, Order: &o}
				}}
			out, err := b.run(ctx, p)
			return nil, out, err
		})

	addTool(s, env, &sdk.Tool{Name: "venue_amend_orders", Annotations: mut,
		InputSchema: schemaFor[amendBatchIn](batchEdits("amendments", 1, MaxBatch, edits{"amount": positive, "price": positive}, nil)),
		Description: "Change the size and/or limit price of several open orders on the venue's default account: " + limits},
		func(ctx context.Context, _ *sdk.CallToolRequest, in amendBatchIn) (*sdk.CallToolResult, batchOut, error) {
			if err := checkBatchSize(len(in.Amendments), "amendments"); err != nil {
				return nil, batchOut{}, err
			}
			if err := checkOnError(in.OnError); err != nil {
				return nil, batchOut{}, err
			}
			ids := make([]string, len(in.Amendments))
			for i, a := range in.Amendments {
				if a.OrderID == "" {
					return nil, batchOut{}, invalidArgument("amendments[%d]: order_id is required", i)
				}
				if (a.Amount != 0 && !validNumber(a.Amount)) || (a.Price != 0 && !validNumber(a.Price)) || (a.Amount == 0 && a.Price == 0) {
					return nil, batchOut{}, invalidArgument("amendments[%d]: give a positive amount and/or price to change", i)
				}
				ids[i] = a.OrderID
				if slices.Index(ids, a.OrderID) != i {
					return nil, batchOut{}, invalidArgument("amendments[%d]: order %s is listed twice", i, a.OrderID)
				}
			}
			ss, err := t.open(accounts, in.Venue)
			if err != nil {
				return nil, batchOut{}, err
			}
			cur, err := currentOrders(ctx, ss, ids)
			if err != nil {
				return nil, batchOut{}, err
			}
			lang := consent.Lang
			now := time.Now()
			reqs := make([]venue.AmendRequest, len(cur))
			var body, details strings.Builder
			for _, o := range cur {
				if err := requireOption(o); err != nil {
					return nil, batchOut{}, err
				}
			}
			for i, o := range cur {
				a := in.Amendments[i]
				reqs[i] = venue.AmendRequest{OrderID: o.ID, Amount: o.Amount, Price: o.Price, PostOnly: amendPostOnly(o, a.PostOnly)}
				if err := checkPostOnlyChange(ss.acc.Venue, o, reqs[i].PostOnly); err != nil {
					return nil, batchOut{}, invalidArgument("amendments[%d]: %s", i, err.(*Error).Message)
				}
				if a.Amount != 0 {
					reqs[i].Amount = a.Amount
				}
				if a.Price != 0 {
					reqs[i].Price = a.Price
				}
				unit := ss.client.PriceUnit(o.Instrument)
				next := venue.OrderRequest{Instrument: o.Instrument, Side: venue.Side(o.Side), Amount: reqs[i].Amount, Price: reqs[i].Price, PostOnly: reqs[i].PostOnly}
				if err := precheck(ctx, ss, next); err != nil {
					if e, ok := err.(*Error); ok {
						return nil, batchOut{}, invalidArgument("amendments[%d]: %s", i, e.Message)
					}
					return nil, batchOut{}, err
				}
				pv := venue.BuildPreview(ctx, t.Quotes, ss.acc.Venue, ss.acc.Network, next, unit, now)
				line := text.F(lang, "batch.amend.line", o.ID, describeOrder(lang, o, unit), fmtAmount(reqs[i].Amount), fmtPrice(reqs[i].Price, unit))
				if c := postOnlyChange(lang, o.PostOnly, reqs[i].PostOnly); c != "" {
					line += "; " + c
				}
				fmt.Fprintf(&body, "%d. %s\n", i+1, line)
				fmt.Fprintf(&details, "%d. %s\n%s\n", i+1, line, marketLine(lang, pv))
			}
			acct := text.F(lang, "order.account", ss.acc.Name)
			body.WriteString(acct)
			p := Prompt{
				Title:   text.F(lang, "batch.amend.title", len(cur), venueNames[ss.acc.Venue], networkLabel(lang, ss.acc.Network)),
				Body:    body.String(),
				Details: details.String() + acct,
			}
			b := batchRun{ss: ss, consent: consent, env: env, tool: "venue_amend_orders", onError: in.OnError, n: len(cur),
				params: func(i int) any { return in.Amendments[i] },
				do: func(ctx context.Context, i int, _ string) batchLegOut {
					o, err := ss.client.AmendOrder(ctx, reqs[i])
					if err != nil {
						return batchLegOut{Error: legError(err, checkOrder(reqs[i].OrderID))}
					}
					return batchLegOut{OK: true, Order: &o}
				}}
			out, err := b.run(ctx, p)
			return nil, out, err
		})
}

// currentOrders fetches each order the batch names before anyone is asked:
// one the venue doesn't know fails the whole call, with nothing shown.
func currentOrders(ctx context.Context, ss session, ids []string) ([]venue.Order, error) {
	cur := make([]venue.Order, len(ids))
	for i, id := range ids {
		o, err := ss.client.GetOrder(ctx, id)
		if err != nil {
			return nil, venueErr(err)
		}
		cur[i] = o
	}
	return cur, nil
}

// placeBatchPrompt lists every order, with the batch's estimated net, in
// the notification; Details adds each order's full preview.
func placeBatchPrompt(lang string, acc secrets.Account, pvs []venue.Preview, reqs []venue.OrderRequest) Prompt {
	var body, details strings.Builder
	for i, r := range reqs {
		head := text.F(lang, "order.head", sideLabel(lang, string(r.Side)), fmtAmount(r.Amount), r.Instrument, fmtPrice(r.Price, pvs[i].PriceUnit))
		line := fmt.Sprintf("%d. %s", i+1, head)
		if m := pvs[i].Market; m != nil && m.Crosses {
			line += text.T(lang, "market.crosses")
		}
		body.WriteString(line + "\n")
	}
	net := batchNetLine(lang, pvs)
	acct := text.F(lang, "order.account", acc.Name)
	body.WriteString(acct + "\n" + net)

	details.WriteString(body.String() + "\n")
	for i, r := range reqs {
		fmt.Fprintf(&details, "\n— %d/%d —\n%s", i+1, len(reqs), orderPrompt(lang, acc, pvs[i], r).Details)
	}
	return Prompt{
		Title:   text.F(lang, "batch.title", len(reqs), venueNames[acc.Venue], networkLabel(lang, acc.Network)),
		Body:    body.String(),
		Details: details.String(),
	}
}

// batchNetLine is the batch's estimated cash effect, fees included: what
// the user pays for a debit structure, receives for a credit one. It needs
// BOSS's book for every leg; without, it says why not rather than add up
// part of it.
func batchNetLine(lang string, pvs []venue.Preview) string {
	var net, worst, fees float64
	for _, pv := range pvs {
		m := pv.Market
		if m == nil {
			return text.F(lang, "batch.net.none", previewUnavailable(lang, pv))
		}
		if pv.Side == venue.Sell {
			net += m.TotalUSD
			worst += m.WorstTotalUSD
		} else {
			net -= m.TotalUSD
			worst -= m.WorstTotalUSD
		}
		fees += m.FeeUSD
	}
	line := text.F(lang, "batch.net.credit", fmtUSD(net), fmtUSD(fees))
	if net < 0 {
		line = text.F(lang, "batch.net.cost", fmtUSD(-net), fmtUSD(fees))
	}
	if worstDiffers(worst, net) {
		// A credit can turn into a cost: each side is named, not signed.
		if worst < 0 {
			line += text.F(lang, "batch.net.worstCost", fmtUSD(-worst))
		} else {
			line += text.F(lang, "batch.net.worstCredit", fmtUSD(worst))
		}
	}
	return line
}
