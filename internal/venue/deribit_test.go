package venue

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/OptionsBoss/bossmcp/internal/secrets"
)

// fakeDeribit is a JSON-RPC server that records every call and answers
// from a per-method table, so tests can check exactly what the client
// sends -- the part a fixture of responses alone can't catch.
type fakeDeribit struct {
	mu      sync.Mutex
	calls   []rpcCall
	auths   int
	expire  bool // next private call answers 13009 once
	answers map[string]string
}

type rpcCall struct {
	Method string
	Params map[string]any
	Auth   string
	URL    string
}

func (f *fakeDeribit) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID     int64          `json:"id"`
		Method string         `json:"method"`
		Params map[string]any `json:"params"`
	}
	json.NewDecoder(r.Body).Decode(&req)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, rpcCall{req.Method, req.Params, r.Header.Get("Authorization"), r.URL.String()})
	reply := func(result string) {
		w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":` + result + `}`))
	}
	if req.Method == "public/auth" {
		f.auths++
		if req.Params["client_secret"] != "SECRET" {
			w.WriteHeader(400)
			w.Write([]byte(`{"jsonrpc":"2.0","error":{"code":13004,"message":"invalid_credentials"}}`))
			return
		}
		reply(`{"access_token":"tok` + string(rune('0'+f.auths)) + `","expires_in":900,"token_type":"bearer"}`)
		return
	}
	if f.expire {
		f.expire = false
		w.WriteHeader(400)
		w.Write([]byte(`{"jsonrpc":"2.0","error":{"code":13009,"message":"unauthorized"}}`))
		return
	}
	if a, ok := f.answers[req.Method]; ok {
		if strings.HasPrefix(a, `{"error"`) {
			w.WriteHeader(400)
			w.Write([]byte(`{"jsonrpc":"2.0",` + a[1:]))
			return
		}
		reply(a)
		return
	}
	w.WriteHeader(400)
	w.Write([]byte(`{"jsonrpc":"2.0","error":{"code":-32601,"message":"method not found"}}`))
}

const orderJSON = `{"order_id":"9876","order_state":"open","order_type":"limit","instrument_name":"BTC-27JUN25-100000-C",
	"direction":"buy","price":0.0125,"amount":0.5,"filled_amount":0,"average_price":0,"post_only":false,
	"time_in_force":"good_til_cancelled","label":"bossmcp-x","creation_timestamp":1750000000000}`

func newFake(t *testing.T) (*fakeDeribit, *deribit) {
	f := &fakeDeribit{answers: map[string]string{
		"private/buy":             `{"order":` + orderJSON + `,"trades":[]}`,
		"private/sell":            `{"order":` + orderJSON + `,"trades":[]}`,
		"private/edit":            `{"order":` + orderJSON + `,"trades":[]}`,
		"private/cancel":          strings.Replace(orderJSON, `"open"`, `"cancelled"`, 1),
		"private/get_order_state": orderJSON,
		"private/get_open_orders": `[` + strings.Replace(orderJSON, `"price":0.0125`, `"price":"market_price"`, 1) + `]`,
		"private/get_positions": `[{"instrument_name":"BTC-27JUN25-100000-C","kind":"option","direction":"buy","size":0.5,
			"average_price":0.0125,"average_price_usd":1250,"mark_price":0.013,"index_price":99900,
			"floating_profit_loss":0.00025,"floating_profit_loss_usd":25,"delta":0.25}]`,
		"private/get_account_summaries": `{"summaries":[{"currency":"BTC","equity":10.5,"balance":10,"available_funds":9,
			"margin_balance":10.4,"initial_margin":1.4,"maintenance_margin":1.1}]}`,
	}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return f, newDeribit(srv.URL, secrets.Credential{APIKey: "KEY", Secret: "SECRET"})
}

func TestDeribitPlaceOrderRequest(t *testing.T) {
	f, d := newFake(t)
	o, err := d.PlaceOrder(context.Background(), OrderRequest{
		Instrument: inst, Side: Buy, Amount: 0.5, Price: 0.0125, TimeInForce: "good_til_cancelled", Label: "bossmcp-x",
	})
	if err != nil {
		t.Fatal(err)
	}
	if o.ID != "9876" || o.State != "open" || o.Price != 0.0125 || o.Amount != 0.5 || o.Created.IsZero() {
		t.Fatalf("order = %+v", o)
	}
	c := f.calls[1]
	if f.calls[0].Method != "public/auth" || c.Method != "private/buy" || c.Auth != "Bearer tok1" {
		t.Fatalf("calls = %+v", f.calls)
	}
	// post_only must be sent even when false: Deribit's default is true.
	if v, ok := c.Params["post_only"]; !ok || v != false {
		t.Fatalf("post_only not sent explicitly as false: %v", c.Params)
	}
	if c.Params["type"] != "limit" || c.Params["amount"] != 0.5 || c.Params["price"] != 0.0125 || c.Params["advanced"] != nil {
		t.Fatalf("params = %v", c.Params)
	}
	// The secret only ever travels in a POST body, never a URL.
	for _, call := range f.calls {
		if strings.Contains(call.URL, "SECRET") {
			t.Fatalf("secret in URL %s", call.URL)
		}
	}
}

func TestDeribitTokenReuseAndRefresh(t *testing.T) {
	f, d := newFake(t)
	ctx := context.Background()
	d.PlaceOrder(ctx, OrderRequest{Instrument: inst, Side: Sell, Amount: 1, Price: 0.02})
	d.OpenOrders(ctx)
	if f.auths != 1 || f.calls[1].Method != "private/sell" {
		t.Fatalf("auths = %d calls = %+v", f.auths, f.calls)
	}
	f.expire = true
	if _, err := d.Positions(ctx); err != nil {
		t.Fatalf("expired token not refreshed: %v", err)
	}
	if f.auths != 2 || f.calls[len(f.calls)-1].Auth != "Bearer tok2" {
		t.Fatalf("auths = %d, last auth %q", f.auths, f.calls[len(f.calls)-1].Auth)
	}
}

func TestDeribitReads(t *testing.T) {
	f, d := newFake(t)
	ctx := context.Background()
	ps, err := d.Positions(ctx)
	if err != nil || len(ps) != 1 || ps[0].Size != 0.5 || ps[0].FloatingPLUSD != 25 {
		t.Fatalf("positions = %+v %v", ps, err)
	}
	if p := f.calls[len(f.calls)-1].Params; p["currency"] != "any" || p["kind"] != "option" {
		t.Fatalf("get_positions params = %v", p)
	}
	bs, err := d.Balances(ctx)
	if err != nil || len(bs) != 1 || bs[0].Currency != "BTC" || bs[0].AvailableFunds != 9 {
		t.Fatalf("balances = %+v %v", bs, err)
	}
	os, err := d.OpenOrders(ctx)
	if err != nil || len(os) != 1 || os[0].Price != 0 {
		t.Fatalf("open orders (price \"market_price\" must decode to 0) = %+v %v", os, err)
	}
	c, err := d.CancelOrder(ctx, "9876")
	if err != nil || c.State != "cancelled" {
		t.Fatalf("cancel = %+v %v", c, err)
	}
	a, err := d.AmendOrder(ctx, AmendRequest{OrderID: "9876", Amount: 1, Price: 0.013})
	if err != nil || a.ID != "9876" {
		t.Fatalf("amend = %+v %v", a, err)
	}
	if p := f.calls[len(f.calls)-1].Params; p["post_only"] != false || p["order_id"] != "9876" {
		t.Fatalf("edit params = %v", p)
	}
}

func TestDeribitErrors(t *testing.T) {
	f, d := newFake(t)
	f.answers["private/buy"] = `{"error":{"code":10043,"message":"price_wrong_tick"}}`
	_, err := d.PlaceOrder(context.Background(), OrderRequest{Instrument: inst, Side: Buy, Amount: 1, Price: 0.01234})
	var ve *Error
	if !errors.As(err, &ve) || ve.Code != "10043" || ve.Message != "price_wrong_tick" {
		t.Fatalf("err = %v", err)
	}

	_, bad := newFake(t)
	bad.cred.Secret = "WRONG"
	_, err = bad.Positions(context.Background())
	if err == nil || !strings.Contains(err.Error(), "13004") || strings.Contains(err.Error(), "WRONG") {
		t.Fatalf("bad credential error = %v (must not echo the secret)", err)
	}
}

func TestPriceUnit(t *testing.T) {
	d := newDeribit("", secrets.Credential{})
	for in, want := range map[string]string{
		inst: "BTC", "ETH-1JAN26-3000-P": "ETH", "BTC_USDC-27JUN25-100000-C": "USDC",
		// Futures and perpetuals: inverse ones are priced in USD, linear
		// ones in their quote, never in the coin.
		"BTC-PERPETUAL": "USD", "BTC-27JUN25": "USD", "BTC_USDC-PERPETUAL": "USDC",
	} {
		if got := d.PriceUnit(in); got != want {
			t.Errorf("PriceUnit(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestIsOption(t *testing.T) {
	for in, want := range map[string]bool{
		inst: true, "ETH-1JAN26-3000-P": true, "BTC_USDC-27JUN25-100000-C": true, "XRP_USDC-27JUN25-0d625-C": true,
		"BTC-USD-250627-100000-C": true, // OKX
		"BTC-PERPETUAL":           false, "BTC-27JUN25": false, "BTC_USDC": false, "BTC-FS-27JUN25_PERP": false,
		"BTC-27JUN25-100000-X": false, "": false,
	} {
		if got := IsOption(in); got != want {
			t.Errorf("IsOption(%q) = %v, want %v", in, got, want)
		}
	}
}

// A request that got no readable answer has an unknown outcome -- unlike
// a venue's rejection, or a login that failed before anything was sent.
func TestDeribitUncertainOutcome(t *testing.T) {
	_, d := newFake(t)
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/public/auth") {
			w.Write([]byte(`{"jsonrpc":"2.0","result":{"access_token":"tok","expires_in":900}}`))
			return
		}
		w.WriteHeader(http.StatusBadGateway)
		w.Write([]byte("<html>502 Bad Gateway</html>"))
	}))
	t.Cleanup(gateway.Close)
	d.base = gateway.URL
	_, err := d.PlaceOrder(context.Background(), OrderRequest{Instrument: inst, Side: Buy, Amount: 1, Price: 0.01})
	var ue *UncertainError
	if !errors.As(err, &ue) || ue.Method != "private/buy" {
		t.Fatalf("502 page: err = %v", err)
	}

	dropped := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/public/auth") {
			w.Write([]byte(`{"jsonrpc":"2.0","result":{"access_token":"tok","expires_in":900}}`))
			return
		}
		conn, _, _ := w.(http.Hijacker).Hijack()
		conn.Close()
	}))
	t.Cleanup(dropped.Close)
	_, d2 := newFake(t)
	d2.base = dropped.URL
	if _, err := d2.CancelOrder(context.Background(), "9876"); !errors.As(err, &ue) {
		t.Fatalf("dropped connection: err = %v", err)
	}

	// The login itself getting no answer: nothing was sent, so it's a
	// plain error.
	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	t.Cleanup(down.Close)
	_, d3 := newFake(t)
	d3.base = down.URL
	if _, err := d3.PlaceOrder(context.Background(), OrderRequest{Instrument: inst, Side: Buy, Amount: 1, Price: 0.01}); err == nil || errors.As(err, &ue) {
		t.Fatalf("failed login: err = %v", err)
	}

}
