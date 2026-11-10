package venue

import (
	"context"
	"fmt"
	"math"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// OKX orders and account (www.okx.com/docs-v5, "Trade" and "Trading
// Account"). Two things set OKX apart, and the adapter hides both:
//   - an option's size is in contracts, each worth ctVal x ctMult of the
//     underlying coin (from GET /api/v5/public/instruments), and must be a
//     multiple of lotSz. Amounts in and out of this adapter are in the
//     coin, like Deribit's; Precheck refuses, before anyone is asked, an
//     amount that isn't a whole number of lots;
//   - cancel, amend and order lookups need the instrument next to the
//     order id, so GetOrder finds the order among the open ones (the only
//     ones cancel and amend can act on).
//
// Post-only, fill-or-kill and immediate-or-cancel are order types of
// their own (ordType); good-til-day doesn't exist (CheckOrder). Orders go
// out in cross margin (tdMode=cross), or as cash in an account in spot
// mode (acctLv 1, where only buying options is possible). Prices are in
// the coin per 1 coin of underlying, as on Deribit (one BTC-USD contract
// is ctVal 1 x ctMult 0.01 = 0.01 BTC).
//
// Cancel and amend are acknowledged before they take effect ("sCode 0
// ... only means that your request has been accepted"): an order still
// open right after a cancel is reported as cancel_requested, and an
// amended one with its new size and price.

const okxPendingPage = 100

// okxContract is what converts one instrument's contracts to coin.
type okxContract struct {
	coin float64 // underlying coin per contract: ctVal x ctMult
	lot  float64 // smallest size step, in contracts
	min  float64 // smallest size, in contracts
}

// okxSpecs caches instrument specs per client, one family at a time.
type okxSpecs struct {
	mu    sync.Mutex
	byID  map[string]okxContract
	tried map[string]bool
}

// family is the instrument family an option belongs to: "BTC-USD" for
// "BTC-USD-250627-100000-C".
func okxFamily(instID string) string {
	p := strings.Split(instID, "-")
	if len(p) < 2 {
		return instID
	}
	return p[0] + "-" + p[1]
}

func (o *okx) contract(ctx context.Context, instID string) (okxContract, error) {
	o.specs.mu.Lock()
	defer o.specs.mu.Unlock()
	if c, ok := o.specs.byID[instID]; ok {
		return c, nil
	}
	fam := okxFamily(instID)
	if o.specs.tried[fam] {
		return okxContract{}, &Error{Venue: "okx", Code: "instrument", Message: "OKX lists no option " + instID}
	}
	var rows []struct {
		InstID string `json:"instId"`
		CtVal  num    `json:"ctVal"`
		CtMult num    `json:"ctMult"`
		LotSz  num    `json:"lotSz"`
		MinSz  num    `json:"minSz"`
	}
	q := url.Values{}
	q.Set("instType", "OPTION")
	q.Set("instFamily", fam)
	if err := o.get(ctx, "public/instruments", q, &rows); err != nil {
		return okxContract{}, err
	}
	if o.specs.byID == nil {
		o.specs.byID, o.specs.tried = map[string]okxContract{}, map[string]bool{}
	}
	o.specs.tried[fam] = true
	for _, r := range rows {
		mult := float64(r.CtMult)
		if mult == 0 {
			mult = 1
		}
		o.specs.byID[r.InstID] = okxContract{coin: float64(r.CtVal) * mult, lot: float64(r.LotSz), min: float64(r.MinSz)}
	}
	c, ok := o.specs.byID[instID]
	if !ok || c.coin <= 0 {
		return okxContract{}, &Error{Venue: "okx", Code: "instrument", Message: "OKX lists no option " + instID}
	}
	return c, nil
}

// contracts converts a coin amount to a contract count, refusing one that
// isn't a whole number of lots.
func (c okxContract) contracts(instID string, amount float64) (string, error) {
	sizeErr := func(format string, a ...any) error {
		return &Error{Venue: "okx", Code: "size", Message: fmt.Sprintf(format, a...)}
	}
	n := amount / c.coin
	lot := c.lot
	if lot <= 0 {
		lot = 1
	}
	steps := math.Round(n / lot)
	if steps <= 0 || math.Abs(n-steps*lot) > 1e-9*math.Max(1, n) {
		return "", sizeErr("on OKX %s trades in lots of %s contracts of %s coin each; %s coin is %s contracts -- use a multiple of %s coin",
			instID, ff(lot), ff(c.coin), ff(amount), ff(n), ff(lot*c.coin))
	}
	sz := steps * lot
	if sz < c.min {
		return "", sizeErr("on OKX the smallest %s order is %s coin", instID, ff(c.min*c.coin))
	}
	return ff(sz), nil
}

// tdMode is the margin mode an order goes out in: cash for an account in
// spot mode, cross otherwise.
func (o *okx) tdMode(ctx context.Context) (string, error) {
	var rows []struct {
		AcctLv string `json:"acctLv"`
	}
	if err := o.get(ctx, "account/config", nil, &rows); err != nil {
		return "", err
	}
	if len(rows) > 0 && rows[0].AcctLv == "1" {
		return "cash", nil
	}
	return "cross", nil
}

func ff(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }

// Precheck refuses, before the user is asked, an order OKX can't take
// as sized.
func (o *okx) Precheck(ctx context.Context, r OrderRequest) error {
	c, err := o.contract(ctx, r.Instrument)
	if err != nil {
		return err
	}
	_, err = c.contracts(r.Instrument, r.Amount)
	return err
}

type okxOrder struct {
	InstID    string `json:"instId"`
	OrdID     string `json:"ordId"`
	ClOrdID   string `json:"clOrdId"`
	Px        num    `json:"px"`
	Sz        num    `json:"sz"`
	AccFillSz num    `json:"accFillSz"`
	AvgPx     num    `json:"avgPx"`
	State     string `json:"state"`
	Side      string `json:"side"`
	OrdType   string `json:"ordType"`
	CTime     num    `json:"cTime"`
}

func (o *okx) order(ctx context.Context, r okxOrder) Order {
	per := 1.0
	if c, err := o.contract(ctx, r.InstID); err == nil {
		per = c.coin
	}
	out := Order{
		ID: r.OrdID, Instrument: r.InstID, Side: r.Side, State: okxState(r.State), Type: "limit",
		Price: float64(r.Px), Amount: float64(r.Sz) * per, Filled: float64(r.AccFillSz) * per, AvgPrice: float64(r.AvgPx),
		Label: r.ClOrdID, Created: time.UnixMilli(int64(r.CTime)).UTC(), TimeInForce: "good_til_cancelled",
	}
	switch r.OrdType {
	case "post_only":
		out.PostOnly = true
	case "fok", "op_fok":
		out.TimeInForce = "fill_or_kill"
	case "ioc":
		out.TimeInForce = "immediate_or_cancel"
	case "market", "optimal_limit_ioc":
		out.Type = "market"
	}
	return out
}

func okxState(s string) string {
	switch s {
	case "live", "partially_filled":
		return "open"
	case "filled":
		return "filled"
	case "canceled", "mmp_canceled":
		return "cancelled"
	}
	return s
}

func okxOrdType(r OrderRequest) string {
	switch {
	case r.PostOnly:
		return "post_only"
	case r.TimeInForce == "fill_or_kill":
		return "fok"
	case r.TimeInForce == "immediate_or_cancel":
		return "ioc"
	}
	return "limit"
}

type okxAck struct {
	OrdID   string `json:"ordId"`
	ClOrdID string `json:"clOrdId"`
}

func (o *okx) PlaceOrder(ctx context.Context, r OrderRequest) (Order, error) {
	if err := CheckOrder("okx", r); err != nil {
		return Order{}, &Error{Venue: "okx", Code: "order", Message: err.Error()}
	}
	c, err := o.contract(ctx, r.Instrument)
	if err != nil {
		return Order{}, err
	}
	sz, err := c.contracts(r.Instrument, r.Amount)
	if err != nil {
		return Order{}, err
	}
	mode, err := o.tdMode(ctx)
	if err != nil {
		return Order{}, err
	}
	body := map[string]string{
		"instId": r.Instrument, "tdMode": mode, "side": string(r.Side), "ordType": okxOrdType(r),
		"sz": sz, "px": ff(r.Price),
	}
	if r.Label != "" {
		body["clOrdId"] = r.Label
	}
	var acks []okxAck
	if err := o.post(ctx, "trade/order", body, &acks); err != nil {
		return Order{}, err
	}
	if len(acks) == 0 {
		return Order{}, &UncertainError{Venue: "okx", Method: "trade/order", Err: fmt.Errorf("accepted, but no order id came back")}
	}
	// The order is in; reading it back is only for its state. If that
	// read fails, report what was sent rather than an error.
	if got, err := o.getOrder(ctx, r.Instrument, acks[0].OrdID); err == nil {
		return got, nil
	}
	tif := r.TimeInForce
	if tif == "" {
		tif = "good_til_cancelled"
	}
	return Order{ID: acks[0].OrdID, Instrument: r.Instrument, Side: string(r.Side), State: "open", Type: "limit",
		Price: r.Price, Amount: r.Amount, PostOnly: r.PostOnly, TimeInForce: tif, Label: r.Label, Created: o.now().UTC()}, nil
}

func (o *okx) getOrder(ctx context.Context, instID, ordID string) (Order, error) {
	q := url.Values{}
	q.Set("instId", instID)
	q.Set("ordId", ordID)
	var rows []okxOrder
	if err := o.get(ctx, "trade/order", q, &rows); err != nil {
		return Order{}, err
	}
	if len(rows) == 0 {
		return Order{}, &Error{Venue: "okx", Code: "not_found", Message: "no order " + ordID}
	}
	return o.order(ctx, rows[0]), nil
}

// GetOrder finds an open order by id: OKX needs the instrument to look an
// order up, and only an open order can be cancelled or amended.
func (o *okx) GetOrder(ctx context.Context, id string) (Order, error) {
	os, err := o.OpenOrders(ctx)
	if err != nil {
		return Order{}, err
	}
	for _, ord := range os {
		if ord.ID == id {
			return ord, nil
		}
	}
	return Order{}, &Error{Venue: "okx", Code: "not_found", Message: "no open option order " + id + " on this account"}
}

func (o *okx) CancelOrder(ctx context.Context, id string) (Order, error) {
	cur, err := o.GetOrder(ctx, id)
	if err != nil {
		return Order{}, err
	}
	var acks []okxAck
	if err := o.post(ctx, "trade/cancel-order", map[string]string{"instId": cur.Instrument, "ordId": id}, &acks); err != nil {
		return Order{}, err
	}
	if got, err := o.getOrder(ctx, cur.Instrument, id); err == nil && got.State != "open" {
		return got, nil
	}
	cur.State = "cancel_requested"
	return cur, nil
}

// AmendOrder changes size and price. OKX applies an amendment
// asynchronously: the answer only says it was accepted, so the order
// returned carries the new size and price on top of its last known state.
func (o *okx) AmendOrder(ctx context.Context, r AmendRequest) (Order, error) {
	cur, err := o.GetOrder(ctx, r.OrderID)
	if err != nil {
		return Order{}, err
	}
	if cur.PostOnly != r.PostOnly {
		return Order{}, &Error{Venue: "okx", Code: "post_only", Message: "OKX can't turn post-only on or off in an open order"}
	}
	c, err := o.contract(ctx, cur.Instrument)
	if err != nil {
		return Order{}, err
	}
	sz, err := c.contracts(cur.Instrument, r.Amount)
	if err != nil {
		return Order{}, err
	}
	body := map[string]string{"instId": cur.Instrument, "ordId": r.OrderID, "newSz": sz, "newPx": ff(r.Price)}
	var acks []okxAck
	if err := o.post(ctx, "trade/amend-order", body, &acks); err != nil {
		return Order{}, err
	}
	cur.Amount, cur.Price = r.Amount, r.Price
	return cur, nil
}

func (o *okx) OpenOrders(ctx context.Context) ([]Order, error) {
	q := url.Values{}
	q.Set("instType", "OPTION")
	q.Set("limit", strconv.Itoa(okxPendingPage))
	out := []Order{}
	for {
		var rows []okxOrder
		if err := o.get(ctx, "trade/orders-pending", q, &rows); err != nil {
			return nil, err
		}
		for _, r := range rows {
			out = append(out, o.order(ctx, r))
		}
		if len(rows) < okxPendingPage {
			return out, nil
		}
		q.Set("after", rows[len(rows)-1].OrdID)
	}
}

func (o *okx) Positions(ctx context.Context) ([]Position, error) {
	q := url.Values{}
	q.Set("instType", "OPTION")
	var rows []struct {
		InstID  string `json:"instId"`
		Pos     num    `json:"pos"`
		PosSide string `json:"posSide"`
		AvgPx   num    `json:"avgPx"`
		MarkPx  num    `json:"markPx"`
		IdxPx   num    `json:"idxPx"`
		Upl     num    `json:"upl"`
		Ccy     string `json:"ccy"`
		DeltaPA num    `json:"deltaPA"`
	}
	if err := o.get(ctx, "account/positions", q, &rows); err != nil {
		return nil, err
	}
	out := make([]Position, 0, len(rows))
	for _, r := range rows {
		c, err := o.contract(ctx, r.InstID)
		if err != nil {
			return nil, err
		}
		// Net mode signs pos; long/short mode names the side instead.
		size := float64(r.Pos) * c.coin
		if r.PosSide == "short" && size > 0 {
			size = -size
		}
		dir := "buy"
		if size < 0 {
			dir = "sell"
		}
		p := Position{
			Instrument: r.InstID, Kind: "option", Direction: dir, Size: size,
			AvgPrice: float64(r.AvgPx), MarkPrice: float64(r.MarkPx), IndexPrice: float64(r.IdxPx),
			FloatingPL: float64(r.Upl), Delta: float64(r.DeltaPA),
		}
		// A coin-margined option's P&L is in the coin: the index converts it.
		if r.Ccy != "" && !IsUSD(r.Ccy) {
			p.AvgPriceUSD = p.AvgPrice * p.IndexPrice
			p.FloatingPLUSD = p.FloatingPL * p.IndexPrice
		} else {
			p.AvgPriceUSD, p.FloatingPLUSD = p.AvgPrice, p.FloatingPL
		}
		out = append(out, p)
	}
	return out, nil
}

func (o *okx) Balances(ctx context.Context) ([]Balance, error) {
	var rows []struct {
		Details []struct {
			Ccy     string `json:"ccy"`
			Eq      num    `json:"eq"`
			CashBal num    `json:"cashBal"`
			AvailEq num    `json:"availEq"`
			AvailBl num    `json:"availBal"`
			Imr     num    `json:"imr"`
			Mmr     num    `json:"mmr"`
		} `json:"details"`
	}
	if err := o.get(ctx, "account/balance", nil, &rows); err != nil {
		return nil, err
	}
	out := []Balance{}
	for _, r := range rows {
		for _, d := range r.Details {
			avail := float64(d.AvailEq)
			if avail == 0 {
				avail = float64(d.AvailBl)
			}
			out = append(out, Balance{
				Currency: d.Ccy, Equity: float64(d.Eq), Balance: float64(d.CashBal), AvailableFunds: avail,
				MarginBalance: float64(d.Eq), InitialMargin: float64(d.Imr), MaintenanceMargin: float64(d.Mmr),
			})
		}
	}
	return out, nil
}

func (o *okx) PriceUnit(instrument string) string { return PriceUnit("okx", instrument) }
