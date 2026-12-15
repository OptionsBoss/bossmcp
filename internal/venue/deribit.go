package venue

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/OptionsBoss/bossmcp/internal/secrets"
)

// Deribit's JSON-RPC over HTTPS (docs.deribit.com, checked 2026-10): POST
// {jsonrpc, id, method, params} to <base>/<method>; private methods take
// "Authorization: Bearer <token>" from public/auth's client_credentials
// grant. Everything here was checked against the docs, not assumed --
// in particular two defaults that would bite a naive client:
//   - private/buy, private/sell and private/edit default post_only to
//     TRUE, so it's always sent explicitly;
//   - an option's amount is in the underlying coin and its price in coin
//     per coin (0.0125 BTC), not USD, unless advanced=usd -- which is
//     never sent, so the unit is always the coin.
var deribitBase = map[secrets.Network]string{
	secrets.Testnet: "https://test.deribit.com/api/v2",
	secrets.Mainnet: "https://www.deribit.com/api/v2",
}

const (
	deribitUnauthorized = 13009 // wrong or expired token
	tokenMargin         = 30 * time.Second
)

type deribit struct {
	base string
	http *http.Client
	cred secrets.Credential
	ids  atomic.Int64

	mu      sync.Mutex
	token   string
	expires time.Time
}

func newDeribit(base string, cred secrets.Credential) *deribit {
	return &deribit{base: base, cred: cred, http: &http.Client{Timeout: 15 * time.Second}}
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (d *deribit) rpc(ctx context.Context, method string, params any, out any, auth bool) error {
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": d.ids.Add(1), "method": method, "params": params})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.base+"/"+method, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if auth {
		tok, err := d.accessToken(ctx)
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	// From here on the request may have reached Deribit: anything short
	// of a readable answer leaves its outcome unknown.
	resp, err := d.http.Do(req)
	if err != nil {
		return &UncertainError{Venue: "deribit", Method: method, Err: err}
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return &UncertainError{Venue: "deribit", Method: method, Err: err}
	}
	var env struct {
		Result json.RawMessage `json:"result"`
		Error  *rpcError       `json:"error"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return &UncertainError{Venue: "deribit", Method: method, Err: fmt.Errorf("HTTP %s, unreadable body", resp.Status)}
	}
	if env.Error != nil {
		return answerError("deribit", method, strconv.Itoa(env.Error.Code), env.Error.Message)
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(env.Result, out); err != nil {
		return &UncertainError{Venue: "deribit", Method: method, Err: fmt.Errorf("decoding result: %w", err)}
	}
	return nil
}

// private calls an authenticated method, re-authenticating once if the
// token was rejected (expired early, revoked, server restart).
func (d *deribit) private(ctx context.Context, method string, params any, out any) error {
	err := d.rpc(ctx, method, params, out, true)
	if e, ok := err.(*Error); ok && e.Code == strconv.Itoa(deribitUnauthorized) {
		d.mu.Lock()
		d.token = ""
		d.mu.Unlock()
		err = d.rpc(ctx, method, params, out, true)
	}
	return err
}

func (d *deribit) accessToken(ctx context.Context) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.token != "" && time.Now().Before(d.expires) {
		return d.token, nil
	}
	var res struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int64  `json:"expires_in"`
	}
	// The secret travels in the POST body over TLS, never in a URL that
	// could end up in a proxy or error log.
	err := d.rpc(ctx, "public/auth", map[string]any{
		"grant_type": "client_credentials", "client_id": d.cred.APIKey, "client_secret": d.cred.Secret,
	}, &res, false)
	var ue *UncertainError
	if errors.As(err, &ue) {
		// Failing to log in changes nothing on the account: the call that
		// needed the token was never sent, so its outcome is known.
		return "", fmt.Errorf("authenticating with deribit: %v", ue.Err)
	}
	if err != nil {
		return "", fmt.Errorf("authenticating with deribit: %w", err)
	}
	d.token = res.AccessToken
	d.expires = time.Now().Add(time.Duration(res.ExpiresIn)*time.Second - tokenMargin)
	return d.token, nil
}

type deribitOrder struct {
	OrderID     string `json:"order_id"`
	State       string `json:"order_state"`
	Type        string `json:"order_type"`
	Instrument  string `json:"instrument_name"`
	Direction   string `json:"direction"`
	Price       num    `json:"price"`
	Amount      num    `json:"amount"`
	Filled      num    `json:"filled_amount"`
	AvgPrice    num    `json:"average_price"`
	PostOnly    bool   `json:"post_only"`
	TimeInForce string `json:"time_in_force"`
	Label       string `json:"label"`
	Created     int64  `json:"creation_timestamp"`
}

func (o deribitOrder) order() Order {
	return Order{
		ID: o.OrderID, Instrument: o.Instrument, Side: o.Direction, State: o.State, Type: o.Type,
		Price: float64(o.Price), Amount: float64(o.Amount), Filled: float64(o.Filled), AvgPrice: float64(o.AvgPrice),
		PostOnly: o.PostOnly, TimeInForce: o.TimeInForce, Label: o.Label, Created: time.UnixMilli(o.Created).UTC(),
	}
}

type orderResult struct {
	Order deribitOrder `json:"order"`
}

func (d *deribit) PlaceOrder(ctx context.Context, r OrderRequest) (Order, error) {
	method := "private/buy"
	if r.Side == Sell {
		method = "private/sell"
	}
	params := map[string]any{
		"instrument_name": r.Instrument,
		"amount":          r.Amount,
		"type":            "limit",
		"price":           r.Price,
		"post_only":       r.PostOnly, // explicit: Deribit's default is true
	}
	if r.TimeInForce != "" {
		params["time_in_force"] = r.TimeInForce
	}
	if r.Label != "" {
		params["label"] = r.Label
	}
	var res orderResult
	if err := d.private(ctx, method, params, &res); err != nil {
		return Order{}, err
	}
	return res.Order.order(), nil
}

func (d *deribit) CancelOrder(ctx context.Context, id string) (Order, error) {
	var o deribitOrder
	if err := d.private(ctx, "private/cancel", map[string]any{"order_id": id}, &o); err != nil {
		return Order{}, err
	}
	return o.order(), nil
}

func (d *deribit) AmendOrder(ctx context.Context, r AmendRequest) (Order, error) {
	var res orderResult
	err := d.private(ctx, "private/edit", map[string]any{
		"order_id": r.OrderID, "amount": r.Amount, "price": r.Price, "post_only": r.PostOnly,
	}, &res)
	if err != nil {
		return Order{}, err
	}
	return res.Order.order(), nil
}

func (d *deribit) GetOrder(ctx context.Context, id string) (Order, error) {
	var o deribitOrder
	if err := d.private(ctx, "private/get_order_state", map[string]any{"order_id": id}, &o); err != nil {
		return Order{}, err
	}
	return o.order(), nil
}

func (d *deribit) OpenOrders(ctx context.Context) ([]Order, error) {
	var os []deribitOrder
	if err := d.private(ctx, "private/get_open_orders", map[string]any{"kind": "option"}, &os); err != nil {
		return nil, err
	}
	out := make([]Order, 0, len(os))
	for _, o := range os {
		out = append(out, o.order())
	}
	return out, nil
}

func (d *deribit) Positions(ctx context.Context) ([]Position, error) {
	var ps []struct {
		Instrument    string `json:"instrument_name"`
		Kind          string `json:"kind"`
		Direction     string `json:"direction"`
		Size          num    `json:"size"`
		AvgPrice      num    `json:"average_price"`
		AvgPriceUSD   num    `json:"average_price_usd"`
		MarkPrice     num    `json:"mark_price"`
		IndexPrice    num    `json:"index_price"`
		FloatingPL    num    `json:"floating_profit_loss"`
		FloatingPLUSD num    `json:"floating_profit_loss_usd"`
		Delta         num    `json:"delta"`
	}
	if err := d.private(ctx, "private/get_positions", map[string]any{"currency": "any", "kind": "option"}, &ps); err != nil {
		return nil, err
	}
	out := make([]Position, 0, len(ps))
	for _, p := range ps {
		out = append(out, Position{
			Instrument: p.Instrument, Kind: p.Kind, Direction: p.Direction, Size: float64(p.Size),
			AvgPrice: float64(p.AvgPrice), AvgPriceUSD: float64(p.AvgPriceUSD), MarkPrice: float64(p.MarkPrice),
			IndexPrice: float64(p.IndexPrice), FloatingPL: float64(p.FloatingPL),
			FloatingPLUSD: float64(p.FloatingPLUSD), Delta: float64(p.Delta),
		})
	}
	return out, nil
}

func (d *deribit) Balances(ctx context.Context) ([]Balance, error) {
	var res struct {
		Summaries []struct {
			Currency          string `json:"currency"`
			Equity            num    `json:"equity"`
			Balance           num    `json:"balance"`
			AvailableFunds    num    `json:"available_funds"`
			MarginBalance     num    `json:"margin_balance"`
			InitialMargin     num    `json:"initial_margin"`
			MaintenanceMargin num    `json:"maintenance_margin"`
		} `json:"summaries"`
	}
	if err := d.private(ctx, "private/get_account_summaries", map[string]any{}, &res); err != nil {
		return nil, err
	}
	out := make([]Balance, 0, len(res.Summaries))
	for _, s := range res.Summaries {
		out = append(out, Balance{
			Currency: s.Currency, Equity: float64(s.Equity), Balance: float64(s.Balance),
			AvailableFunds: float64(s.AvailableFunds), MarginBalance: float64(s.MarginBalance),
			InitialMargin: float64(s.InitialMargin), MaintenanceMargin: float64(s.MaintenanceMargin),
		})
	}
	return out, nil
}

func (d *deribit) PriceUnit(instrument string) string { return PriceUnit("deribit", instrument) }
