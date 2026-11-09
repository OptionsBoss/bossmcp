package venue

import (
	"context"
	"net/url"
	"strings"
	"time"
)

// Bybit v5 orders and account (bybit-exchange.github.io/docs/v5, "Trade",
// "Position", "Account"), category=option, unified trading account.
// An option's qty is in the underlying coin and its price in the
// settlement stablecoin (USDC, or USDT for symbols ending in -USDT), so
// amounts pass through unchanged. Post-only, fill-or-kill and
// immediate-or-cancel are values of timeInForce; there is no good-til-day
// (CheckOrder). Options require an orderLinkId, which is the order's
// label. Cancel and amend need the symbol next to the order id, so
// GetOrder finds the order among the open ones first.
//
// Create, cancel and amend are acknowledged before they take effect
// ("This request is asynchronous"): an order still open right after a
// cancel is reported as cancel_requested, an amended one with its new
// size and price.

const bybitOrderPage = 50

type bybitOrder struct {
	OrderID     string `json:"orderId"`
	OrderLinkID string `json:"orderLinkId"`
	Symbol      string `json:"symbol"`
	Side        string `json:"side"`
	Price       num    `json:"price"`
	Qty         num    `json:"qty"`
	CumExecQty  num    `json:"cumExecQty"`
	AvgPrice    num    `json:"avgPrice"`
	OrderStatus string `json:"orderStatus"`
	OrderType   string `json:"orderType"`
	TimeInForce string `json:"timeInForce"`
	CreatedTime num    `json:"createdTime"`
}

func (r bybitOrder) order() Order {
	o := Order{
		ID: r.OrderID, Instrument: r.Symbol, Side: strings.ToLower(r.Side), State: bybitState(r.OrderStatus),
		Type: strings.ToLower(r.OrderType), Price: float64(r.Price), Amount: float64(r.Qty), Filled: float64(r.CumExecQty),
		AvgPrice: float64(r.AvgPrice), Label: r.OrderLinkID, Created: time.UnixMilli(int64(r.CreatedTime)).UTC(),
		TimeInForce: "good_til_cancelled",
	}
	switch r.TimeInForce {
	case "PostOnly":
		o.PostOnly = true
	case "FOK":
		o.TimeInForce = "fill_or_kill"
	case "IOC":
		o.TimeInForce = "immediate_or_cancel"
	}
	return o
}

func bybitState(s string) string {
	switch s {
	case "New", "PartiallyFilled", "Untriggered":
		return "open"
	case "Filled":
		return "filled"
	case "Cancelled", "PartiallyFilledCanceled", "Deactivated":
		return "cancelled"
	case "Rejected":
		return "rejected"
	}
	return strings.ToLower(s)
}

func bybitTIF(r OrderRequest) string {
	switch {
	case r.PostOnly:
		return "PostOnly"
	case r.TimeInForce == "fill_or_kill":
		return "FOK"
	case r.TimeInForce == "immediate_or_cancel":
		return "IOC"
	}
	return "GTC"
}

func bybitSide(s Side) string {
	if s == Sell {
		return "Sell"
	}
	return "Buy"
}

type bybitAck struct {
	OrderID     string `json:"orderId"`
	OrderLinkID string `json:"orderLinkId"`
}

func (b *bybit) PlaceOrder(ctx context.Context, r OrderRequest) (Order, error) {
	if err := CheckOrder("bybit", r); err != nil {
		return Order{}, &Error{Venue: "bybit", Code: "order", Message: err.Error()}
	}
	label := r.Label
	if label == "" {
		// Required for options; BOSSMCP always sets one, this is for
		// other callers.
		label = "bossmcp" + b.now().UTC().Format("20060102150405.000")
		label = strings.ReplaceAll(label, ".", "")
	}
	body := map[string]string{
		"category": "option", "symbol": r.Instrument, "side": bybitSide(r.Side), "orderType": "Limit",
		"qty": ff(r.Amount), "price": ff(r.Price), "timeInForce": bybitTIF(r), "orderLinkId": label,
	}
	var ack bybitAck
	if err := b.post(ctx, "order/create", body, &ack); err != nil {
		return Order{}, err
	}
	// The order is in; reading it back is only for its state.
	if got, err := b.lookup(ctx, url.Values{"symbol": {r.Instrument}, "orderId": {ack.OrderID}}); err == nil {
		return got, nil
	}
	tif := r.TimeInForce
	if tif == "" {
		tif = "good_til_cancelled"
	}
	return Order{ID: ack.OrderID, Instrument: r.Instrument, Side: string(r.Side), State: "open", Type: "limit",
		Price: r.Price, Amount: r.Amount, PostOnly: r.PostOnly, TimeInForce: tif, Label: label, Created: b.now().UTC()}, nil
}

// lookup reads one order from the open ones (order/realtime), then from
// recent history.
func (b *bybit) lookup(ctx context.Context, q url.Values) (Order, error) {
	q.Set("category", "option")
	for _, path := range []string{"order/realtime", "order/history"} {
		var res struct {
			List []bybitOrder `json:"list"`
		}
		if err := b.get(ctx, path, q, &res); err != nil {
			return Order{}, err
		}
		if len(res.List) > 0 {
			return res.List[0].order(), nil
		}
	}
	return Order{}, &Error{Venue: "bybit", Code: "not_found", Message: "no order " + q.Get("orderId")}
}

// GetOrder finds an open order by id: cancel and amend need its symbol,
// and only an open order can be cancelled or amended.
func (b *bybit) GetOrder(ctx context.Context, id string) (Order, error) {
	os, err := b.OpenOrders(ctx)
	if err != nil {
		return Order{}, err
	}
	for _, o := range os {
		if o.ID == id {
			return o, nil
		}
	}
	return Order{}, &Error{Venue: "bybit", Code: "not_found", Message: "no open option order " + id + " on this account"}
}

func (b *bybit) CancelOrder(ctx context.Context, id string) (Order, error) {
	cur, err := b.GetOrder(ctx, id)
	if err != nil {
		return Order{}, err
	}
	var ack bybitAck
	if err := b.post(ctx, "order/cancel", map[string]string{"category": "option", "symbol": cur.Instrument, "orderId": id}, &ack); err != nil {
		return Order{}, err
	}
	if got, err := b.lookup(ctx, url.Values{"symbol": {cur.Instrument}, "orderId": {id}}); err == nil && got.State != "open" {
		return got, nil
	}
	cur.State = "cancel_requested"
	return cur, nil
}

// AmendOrder changes size and price; Bybit can't change an order's time
// in force, post-only included.
func (b *bybit) AmendOrder(ctx context.Context, r AmendRequest) (Order, error) {
	cur, err := b.GetOrder(ctx, r.OrderID)
	if err != nil {
		return Order{}, err
	}
	if cur.PostOnly != r.PostOnly {
		return Order{}, &Error{Venue: "bybit", Code: "post_only", Message: "Bybit can't turn post-only on or off in an open order"}
	}
	body := map[string]string{
		"category": "option", "symbol": cur.Instrument, "orderId": r.OrderID, "qty": ff(r.Amount), "price": ff(r.Price),
	}
	var ack bybitAck
	if err := b.post(ctx, "order/amend", body, &ack); err != nil {
		return Order{}, err
	}
	cur.Amount, cur.Price = r.Amount, r.Price
	return cur, nil
}

func (b *bybit) OpenOrders(ctx context.Context) ([]Order, error) {
	q := url.Values{}
	q.Set("category", "option")
	q.Set("limit", "50")
	out := []Order{}
	for {
		var res struct {
			List           []bybitOrder `json:"list"`
			NextPageCursor string       `json:"nextPageCursor"`
		}
		if err := b.get(ctx, "order/realtime", q, &res); err != nil {
			return nil, err
		}
		for _, r := range res.List {
			if o := r.order(); o.State == "open" {
				out = append(out, o)
			}
		}
		if res.NextPageCursor == "" || len(res.List) < bybitOrderPage {
			return out, nil
		}
		q.Set("cursor", res.NextPageCursor)
	}
}

func (b *bybit) Positions(ctx context.Context) ([]Position, error) {
	q := url.Values{}
	q.Set("category", "option")
	q.Set("limit", "200")
	out := []Position{}
	for {
		var res struct {
			List []struct {
				Symbol        string `json:"symbol"`
				Side          string `json:"side"`
				Size          num    `json:"size"`
				AvgPrice      num    `json:"avgPrice"`
				MarkPrice     num    `json:"markPrice"`
				UnrealisedPnl num    `json:"unrealisedPnl"`
				Delta         num    `json:"delta"`
			} `json:"list"`
			NextPageCursor string `json:"nextPageCursor"`
		}
		if err := b.get(ctx, "position/list", q, &res); err != nil {
			return nil, err
		}
		for _, r := range res.List {
			size := float64(r.Size)
			if size == 0 {
				continue
			}
			dir := "buy"
			if strings.EqualFold(r.Side, "sell") {
				dir, size = "sell", -size
			}
			// Priced in a USD stablecoin: the USD figures are the same.
			out = append(out, Position{
				Instrument: r.Symbol, Kind: "option", Direction: dir, Size: size,
				AvgPrice: float64(r.AvgPrice), AvgPriceUSD: float64(r.AvgPrice), MarkPrice: float64(r.MarkPrice),
				FloatingPL: float64(r.UnrealisedPnl), FloatingPLUSD: float64(r.UnrealisedPnl), Delta: float64(r.Delta),
			})
		}
		if res.NextPageCursor == "" || len(res.List) == 0 {
			return out, nil
		}
		q.Set("cursor", res.NextPageCursor)
	}
}

func (b *bybit) Balances(ctx context.Context) ([]Balance, error) {
	q := url.Values{}
	q.Set("accountType", "UNIFIED")
	var res struct {
		List []struct {
			TotalEquity            num `json:"totalEquity"`
			TotalWalletBalance     num `json:"totalWalletBalance"`
			TotalMarginBalance     num `json:"totalMarginBalance"`
			TotalAvailableBalance  num `json:"totalAvailableBalance"`
			TotalInitialMargin     num `json:"totalInitialMargin"`
			TotalMaintenanceMargin num `json:"totalMaintenanceMargin"`
			Coin                   []struct {
				Coin            string `json:"coin"`
				Equity          num    `json:"equity"`
				WalletBalance   num    `json:"walletBalance"`
				TotalPositionIM num    `json:"totalPositionIM"`
				TotalOrderIM    num    `json:"totalOrderIM"`
				TotalPositionMM num    `json:"totalPositionMM"`
			} `json:"coin"`
		} `json:"list"`
	}
	if err := b.get(ctx, "account/wallet-balance", q, &res); err != nil {
		return nil, err
	}
	// A unified account margins in USD across its coins: what's available
	// and the margin balance exist only for the whole account, reported as
	// currency "USD". Per coin, what's free is not reported (Bybit
	// deprecated availableToWithdraw) and is left at 0.
	out := []Balance{}
	for _, acct := range res.List {
		out = append(out, Balance{
			Currency: "USD", Equity: float64(acct.TotalEquity), Balance: float64(acct.TotalWalletBalance),
			AvailableFunds: float64(acct.TotalAvailableBalance), MarginBalance: float64(acct.TotalMarginBalance),
			InitialMargin: float64(acct.TotalInitialMargin), MaintenanceMargin: float64(acct.TotalMaintenanceMargin),
		})
		for _, c := range acct.Coin {
			out = append(out, Balance{
				Currency: c.Coin, Equity: float64(c.Equity), Balance: float64(c.WalletBalance),
				InitialMargin:     float64(c.TotalPositionIM) + float64(c.TotalOrderIM),
				MaintenanceMargin: float64(c.TotalPositionMM),
			})
		}
	}
	return out, nil
}

func (b *bybit) PriceUnit(instrument string) string { return PriceUnit("bybit", instrument) }
