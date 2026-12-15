package venue

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/OptionsBoss/bossmcp/internal/secrets"
)

// restFake answers "METHOD /path" from a table and records every request,
// so the OKX and Bybit order tests can check exactly what was sent and
// how it was signed.
type restFake struct {
	mu      sync.Mutex
	answers map[string]string
	reqs    []restReq
}

type restReq struct {
	Method, Path, Query string
	Body                map[string]string
	Header              http.Header
	raw                 string
}

func (f *restFake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	var body map[string]string
	json.Unmarshal(raw, &body)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reqs = append(f.reqs, restReq{r.Method, r.URL.Path, r.URL.RawQuery, body, r.Header.Clone(), string(raw)})
	a, ok := f.answers[r.Method+" "+r.URL.Path]
	if !ok {
		w.WriteHeader(404)
		w.Write([]byte(`{"code":"404","msg":"no answer for ` + r.Method + " " + r.URL.Path + `","retCode":404,"retMsg":"no answer"}`))
		return
	}
	w.Write([]byte(a))
}

func (f *restFake) sent(method, path string) []restReq {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []restReq
	for _, r := range f.reqs {
		if r.Method == method && r.Path == path {
			out = append(out, r)
		}
	}
	return out
}

func serve(t *testing.T, f *restFake) string {
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return srv.URL
}

// ---- OKX

const okxInst = "BTC-USD-261127-100000-C"

func okxOK(data string) string { return `{"code":"0","msg":"","data":` + data + `}` }

const okxPending = `[{"instId":"` + okxInst + `","ordId":"555","clOrdId":"bossmcpabc","px":"0.0125","sz":"50","accFillSz":"10",
	"avgPx":"0.012","state":"partially_filled","side":"buy","ordType":"post_only","cTime":"1750000000000"}]`

func newOKXFake(t *testing.T, acctLv string) (*restFake, *okx) {
	f := &restFake{answers: map[string]string{
		// ctVal 1 x ctMult 0.01: one contract is 0.01 BTC (live data, 2026-11).
		"GET /api/v5/public/instruments":   okxOK(`[{"instId":"` + okxInst + `","ctVal":"1","ctMult":"0.01","ctValCcy":"BTC","lotSz":"1","minSz":"1"}]`),
		"GET /api/v5/account/config":       okxOK(`[{"acctLv":"` + acctLv + `"}]`),
		"POST /api/v5/trade/order":         okxOK(`[{"ordId":"555","clOrdId":"bossmcpabc","sCode":"0","sMsg":""}]`),
		"GET /api/v5/trade/order":          okxOK(strings.Replace(okxPending, "partially_filled", "live", 1)),
		"GET /api/v5/trade/orders-pending": okxOK(okxPending),
		"POST /api/v5/trade/cancel-order":  okxOK(`[{"ordId":"555","sCode":"0","sMsg":""}]`),
		"POST /api/v5/trade/amend-order":   okxOK(`[{"ordId":"555","sCode":"0","sMsg":""}]`),
	}}
	return f, newOKX(serve(t, f), true, secrets.Credential{APIKey: "KEY", Secret: "SECRET", Passphrase: "PASS"})
}

func TestOKXPlaceOrderConvertsAndSigns(t *testing.T) {
	f, o := newOKXFake(t, "2")
	ord, err := o.PlaceOrder(context.Background(), OrderRequest{Instrument: okxInst, Side: Buy, Amount: 0.5, Price: 0.0125, PostOnly: true, Label: "bossmcpabc"})
	if err != nil {
		t.Fatal(err)
	}
	p := f.sent("POST", "/api/v5/trade/order")
	if len(p) != 1 {
		t.Fatalf("sent %d orders", len(p))
	}
	b := p[0].Body
	// 0.5 BTC is 50 contracts of 0.01 BTC; the price stays in BTC.
	want := map[string]string{"instId": okxInst, "tdMode": "cross", "side": "buy", "ordType": "post_only", "sz": "50", "px": "0.0125", "clOrdId": "bossmcpabc"}
	for k, v := range want {
		if b[k] != v {
			t.Errorf("%s = %q, want %q (body %v)", k, b[k], v, b)
		}
	}
	h := p[0].Header
	mac := hmac.New(sha256.New, []byte("SECRET"))
	mac.Write([]byte(h.Get("OK-ACCESS-TIMESTAMP") + "POST" + "/api/v5/trade/order" + p[0].raw))
	if h.Get("OK-ACCESS-SIGN") != base64.StdEncoding.EncodeToString(mac.Sum(nil)) || h.Get("OK-ACCESS-PASSPHRASE") != "PASS" ||
		h.Get("x-simulated-trading") != "1" {
		t.Fatalf("POST not signed as OKX expects: %v", h)
	}
	// Read back in coin: 50 contracts = 0.5 BTC, 10 filled = 0.1 BTC.
	if ord.ID != "555" || ord.Amount != 0.5 || ord.Filled != 0.1 || !ord.PostOnly || ord.State != "open" || ord.Label != "bossmcpabc" {
		t.Fatalf("order = %+v", ord)
	}
}

func TestOKXSpotModeSendsCash(t *testing.T) {
	f, o := newOKXFake(t, "1")
	if _, err := o.PlaceOrder(context.Background(), OrderRequest{Instrument: okxInst, Side: Buy, Amount: 0.01, Price: 0.01, TimeInForce: "fill_or_kill"}); err != nil {
		t.Fatal(err)
	}
	if b := f.sent("POST", "/api/v5/trade/order")[0].Body; b["tdMode"] != "cash" || b["ordType"] != "fok" || b["sz"] != "1" {
		t.Fatalf("body = %v", b)
	}
}

func TestOKXPrecheckRefusesPartialContracts(t *testing.T) {
	f, o := newOKXFake(t, "2")
	err := o.Precheck(context.Background(), OrderRequest{Instrument: okxInst, Side: Buy, Amount: 0.015, Price: 0.01})
	var ve *Error
	if !errors.As(err, &ve) || !strings.Contains(ve.Message, "0.01") {
		t.Fatalf("0.015 BTC = 1.5 contracts: err = %v", err)
	}
	if err := o.Precheck(context.Background(), OrderRequest{Instrument: okxInst, Side: Buy, Amount: 0.3, Price: 0.01}); err != nil {
		t.Fatalf("0.3 BTC = 30 contracts (float noise must not matter): %v", err)
	}
	if err := o.Precheck(context.Background(), OrderRequest{Instrument: "BTC-USD-261127-1-C", Side: Buy, Amount: 1, Price: 0.01}); !errors.As(err, &ve) {
		t.Fatalf("unlisted instrument: err = %v", err)
	}
	if n := len(f.sent("GET", "/api/v5/public/instruments")); n != 1 {
		t.Fatalf("instrument specs read %d times, want once per family", n)
	}
	if len(f.sent("POST", "/api/v5/trade/order")) != 0 {
		t.Fatal("Precheck sent an order")
	}
}

func TestOKXRejectionCarriesSCode(t *testing.T) {
	f, o := newOKXFake(t, "2")
	f.answers["POST /api/v5/trade/order"] = `{"code":"1","msg":"All operations failed","data":[{"ordId":"","sCode":"51008","sMsg":"Order failed. Insufficient balance"}]}`
	_, err := o.PlaceOrder(context.Background(), OrderRequest{Instrument: okxInst, Side: Buy, Amount: 0.01, Price: 0.01})
	var ve *Error
	if !errors.As(err, &ve) || ve.Code != "51008" || !strings.Contains(ve.Message, "Insufficient") {
		t.Fatalf("err = %v", err)
	}
}

func TestOKXCancelAndAmendFindTheInstrument(t *testing.T) {
	f, o := newOKXFake(t, "2")
	ctx := context.Background()
	if _, err := o.CancelOrder(ctx, "nope"); err == nil {
		t.Fatal("cancelling an unknown order must fail")
	}
	// The read-back still shows it live: acknowledged, not yet done.
	c, err := o.CancelOrder(ctx, "555")
	if err != nil || c.State != "cancel_requested" {
		t.Fatalf("cancel = %+v, %v", c, err)
	}
	if b := f.sent("POST", "/api/v5/trade/cancel-order")[0].Body; b["instId"] != okxInst || b["ordId"] != "555" {
		t.Fatalf("cancel body = %v", b)
	}
	a, err := o.AmendOrder(ctx, AmendRequest{OrderID: "555", Amount: 0.2, Price: 0.013, PostOnly: true})
	if err != nil || a.Amount != 0.2 || a.Price != 0.013 {
		t.Fatalf("amend = %+v, %v", a, err)
	}
	if b := f.sent("POST", "/api/v5/trade/amend-order")[0].Body; b["instId"] != okxInst || b["newSz"] != "20" || b["newPx"] != "0.013" {
		t.Fatalf("amend body = %v", b)
	}
	if _, err := o.AmendOrder(ctx, AmendRequest{OrderID: "555", Amount: 0.2, Price: 0.013, PostOnly: false}); err == nil {
		t.Fatal("OKX can't turn post-only off; the adapter must refuse")
	}
}

func TestOKXPositionsAndBalances(t *testing.T) {
	f, o := newOKXFake(t, "2")
	f.answers["GET /api/v5/account/positions"] = okxOK(`[{"instId":"` + okxInst + `","pos":"-30","posSide":"net","avgPx":"0.01",
		"markPx":"0.012","idxPx":"100000","upl":"-0.0006","ccy":"BTC","deltaPA":"-0.09"}]`)
	f.answers["GET /api/v5/account/balance"] = okxOK(`[{"details":[{"ccy":"BTC","eq":"1.5","cashBal":"1.4","availEq":"1.2","availBal":"","imr":"0.2","mmr":"0.1"}]}]`)
	ps, err := o.Positions(context.Background())
	if err != nil || len(ps) != 1 {
		t.Fatalf("positions = %+v, %v", ps, err)
	}
	if p := ps[0]; p.Size != -0.3 || p.Direction != "sell" || math.Abs(p.FloatingPLUSD+60) > 1e-9 || p.Delta != -0.09 {
		t.Fatalf("position = %+v", p)
	}
	bs, err := o.Balances(context.Background())
	if err != nil || len(bs) != 1 || bs[0].AvailableFunds != 1.2 || bs[0].InitialMargin != 0.2 {
		t.Fatalf("balances = %+v, %v", bs, err)
	}
	if q := f.sent("GET", "/api/v5/account/balance")[0].Query; q != "" {
		t.Fatalf("balance query = %q", q)
	}
}

// ---- Bybit

const bybitInst = "BTC-27NOV26-100000-C"

func bybitOK(result string) string { return `{"retCode":0,"retMsg":"OK","result":` + result + `}` }

const bybitOpen = `{"list":[{"orderId":"o-1","orderLinkId":"bossmcpabc","symbol":"` + bybitInst + `","side":"Buy","price":"1250",
	"qty":"0.5","cumExecQty":"0.1","avgPrice":"1240","orderStatus":"PartiallyFilled","orderType":"Limit","timeInForce":"PostOnly",
	"createdTime":"1750000000000"}],"nextPageCursor":""}`

func newBybitFake(t *testing.T) (*restFake, *bybit) {
	f := &restFake{answers: map[string]string{
		"POST /v5/order/create":  bybitOK(`{"orderId":"o-1","orderLinkId":"bossmcpabc"}`),
		"GET /v5/order/realtime": bybitOK(bybitOpen),
		"POST /v5/order/cancel":  bybitOK(`{"orderId":"o-1","orderLinkId":"bossmcpabc"}`),
		"POST /v5/order/amend":   bybitOK(`{"orderId":"o-1","orderLinkId":"bossmcpabc"}`),
	}}
	return f, newBybit(serve(t, f), secrets.Credential{APIKey: "KEY", Secret: "SECRET"})
}

func TestBybitPlaceOrderSignsBody(t *testing.T) {
	f, b := newBybitFake(t)
	ord, err := b.PlaceOrder(context.Background(), OrderRequest{Instrument: bybitInst, Side: Sell, Amount: 0.5, Price: 1250, TimeInForce: "immediate_or_cancel", Label: "bossmcpabc"})
	if err != nil {
		t.Fatal(err)
	}
	p := f.sent("POST", "/v5/order/create")[0]
	want := map[string]string{"category": "option", "symbol": bybitInst, "side": "Sell", "orderType": "Limit", "qty": "0.5", "price": "1250", "timeInForce": "IOC", "orderLinkId": "bossmcpabc"}
	for k, v := range want {
		if p.Body[k] != v {
			t.Errorf("%s = %q, want %q", k, p.Body[k], v)
		}
	}
	mac := hmac.New(sha256.New, []byte("SECRET"))
	mac.Write([]byte(p.Header.Get("X-BAPI-TIMESTAMP") + "KEY" + bybitRecvWindow + p.raw))
	if p.Header.Get("X-BAPI-SIGN") != hex.EncodeToString(mac.Sum(nil)) || p.Query != "" {
		t.Fatalf("POST not signed over its body: %v", p.Header)
	}
	if ord.ID != "o-1" || ord.Side != "buy" || !ord.PostOnly || ord.State != "open" {
		t.Fatalf("order read back = %+v", ord)
	}
}

func TestBybitCancelAmendNeedSymbol(t *testing.T) {
	f, b := newBybitFake(t)
	ctx := context.Background()
	if _, err := b.AmendOrder(ctx, AmendRequest{OrderID: "missing", Amount: 1, Price: 1}); err == nil {
		t.Fatal("amending an unknown order must fail")
	}
	c, err := b.CancelOrder(ctx, "o-1")
	if err != nil || c.State != "cancel_requested" {
		t.Fatalf("cancel = %+v, %v", c, err)
	}
	if body := f.sent("POST", "/v5/order/cancel")[0].Body; body["symbol"] != bybitInst || body["category"] != "option" || body["orderId"] != "o-1" {
		t.Fatalf("cancel body = %v", body)
	}
	a, err := b.AmendOrder(ctx, AmendRequest{OrderID: "o-1", Amount: 0.4, Price: 1300, PostOnly: true})
	if err != nil || a.Amount != 0.4 || a.Price != 1300 {
		t.Fatalf("amend = %+v, %v", a, err)
	}
	if body := f.sent("POST", "/v5/order/amend")[0].Body; body["symbol"] != bybitInst || body["qty"] != "0.4" || body["price"] != "1300" {
		t.Fatalf("amend body = %v", body)
	}
	if _, err := b.AmendOrder(ctx, AmendRequest{OrderID: "o-1", Amount: 0.4, Price: 1300}); err == nil {
		t.Fatal("Bybit can't turn post-only off; the adapter must refuse")
	}
}

func TestBybitPositionsAndBalances(t *testing.T) {
	f, b := newBybitFake(t)
	f.answers["GET /v5/position/list"] = bybitOK(`{"list":[
		{"symbol":"` + bybitInst + `","side":"Sell","size":"0.3","avgPrice":"1000","markPrice":"1100","unrealisedPnl":"-30","delta":"-0.12"},
		{"symbol":"BTC-27NOV26-90000-C","side":"","size":"0"}],"nextPageCursor":""}`)
	f.answers["GET /v5/account/wallet-balance"] = bybitOK(`{"list":[{"totalEquity":"5000","totalWalletBalance":"4900","totalMarginBalance":"4950",
		"totalAvailableBalance":"4000","totalInitialMargin":"950","totalMaintenanceMargin":"400",
		"coin":[{"coin":"USDC","equity":"5000","walletBalance":"4900","totalPositionIM":"900","totalOrderIM":"50","totalPositionMM":"400"}]}]}`)
	ps, err := b.Positions(context.Background())
	if err != nil || len(ps) != 1 || ps[0].Size != -0.3 || ps[0].Direction != "sell" || ps[0].FloatingPLUSD != -30 {
		t.Fatalf("positions = %+v, %v", ps, err)
	}
	bs, err := b.Balances(context.Background())
	if err != nil || len(bs) != 2 || bs[0].Currency != "USD" || bs[0].AvailableFunds != 4000 || bs[1].InitialMargin != 950 {
		t.Fatalf("balances = %+v, %v", bs, err)
	}
}

func TestBybitAndOKXUncertainOutcome(t *testing.T) {
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		w.Write([]byte("<html>502</html>"))
	}))
	t.Cleanup(gateway.Close)
	b := newBybit(gateway.URL, secrets.Credential{APIKey: "K", Secret: "S"})
	var ue *UncertainError
	if _, err := b.PlaceOrder(context.Background(), OrderRequest{Instrument: bybitInst, Side: Buy, Amount: 0.1, Price: 1000, Label: "x"}); !errors.As(err, &ue) {
		t.Fatalf("bybit: err = %v", err)
	}
	// OKX reads the instrument's specs first: with no answer to those,
	// nothing was sent.
	f, o := newOKXFake(t, "2")
	f.answers["POST /api/v5/trade/order"] = "<html>502</html>"
	if _, err := o.PlaceOrder(context.Background(), OrderRequest{Instrument: okxInst, Side: Buy, Amount: 0.01, Price: 0.01}); !errors.As(err, &ue) {
		t.Fatalf("okx: err = %v", err)
	}
}

func TestVenueRulesBeforeConsent(t *testing.T) {
	for _, v := range []string{"okx", "bybit"} {
		if CheckOrder(v, OrderRequest{TimeInForce: "good_til_day"}) == nil {
			t.Errorf("%s accepted good_til_day", v)
		}
		if CheckOrder(v, OrderRequest{TimeInForce: "fill_or_kill", PostOnly: true}) == nil {
			t.Errorf("%s accepted post-only fill-or-kill", v)
		}
		if AmendsPostOnly(v) {
			t.Errorf("%s claims to amend post-only", v)
		}
	}
	if CheckOrder("deribit", OrderRequest{TimeInForce: "good_til_day"}) != nil || !AmendsPostOnly("deribit") {
		t.Error("deribit rules changed")
	}
	if l := OrderLabel("0123456789abcdef", 8); l != "bossmcp0123456789abcdefn8" || len(l) > 32 {
		t.Errorf("label %q", l)
	}
	for in, want := range map[[2]string]string{
		{"okx", okxInst}: "BTC", {"bybit", bybitInst}: "USDC", {"bybit", bybitInst + "-USDT"}: "USDT", {"okx", "BTC-USD-SWAP"}: "",
	} {
		if got := PriceUnit(in[0], in[1]); got != want {
			t.Errorf("PriceUnit(%v) = %q, want %q", in, got, want)
		}
	}
	for _, v := range secrets.Venues {
		if _, err := NewClient(v, secrets.Testnet, secrets.Credential{}); err != nil || !TradingSupported(v) {
			t.Errorf("%s has no trading client: %v", v, err)
		}
	}
}

// Some error codes are a venue saying it doesn't know either: they must
// not read as a rejection, or the AI would be told nothing changed and
// place the order twice. Any other code still is one.
func TestAmbiguousCodesAreUncertain(t *testing.T) {
	for _, c := range []struct {
		venue, code string
		uncertain   bool
	}{{"okx", "50004", true}, {"okx", "51149", true}, {"okx", "51008", false}, {"bybit", "10000", true}, {"bybit", "110007", false}, {"deribit", "11094", true}, {"deribit", "10009", false}} {
		err := answerError(c.venue, "order", c.code, "x")
		var ue *UncertainError
		if errors.As(err, &ue) != c.uncertain {
			t.Errorf("%s %s: %v, uncertain want %v", c.venue, c.code, err, c.uncertain)
		}
	}
}
