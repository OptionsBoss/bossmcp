package venue

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/OptionsBoss/bossmcp/internal/secrets"
)

var (
	t0 = time.Date(2026, 10, 20, 12, 0, 0, 0, time.UTC)
	hq = func(days int) HistoryQuery {
		return HistoryQuery{Start: t0.AddDate(0, 0, -days), End: t0, Limit: 100}
	}
)

func TestHistoryUnsupportedVenue(t *testing.T) {
	if _, err := NewHistory("ftx", secrets.Testnet, secrets.Credential{}); err != ErrUnsupported {
		t.Fatalf("err = %v", err)
	}
	for _, v := range secrets.Venues {
		if _, err := NewHistory(v, secrets.Testnet, secrets.Credential{APIKey: "k", Secret: "s"}); err != nil {
			t.Errorf("%s has no history reader: %v", v, err)
		}
	}
}

func TestFinishTradesDedupesSortsAndCuts(t *testing.T) {
	a := Trade{ID: "a", Time: t0}
	b := Trade{ID: "b", Time: t0.Add(time.Minute)}
	c := Trade{ID: "c", Time: t0.Add(2 * time.Minute)}
	out, cut := finishTrades([]Trade{a, b, b, c}, 2)
	if !cut || len(out) != 2 || out[0].ID != "c" || out[1].ID != "b" {
		t.Fatalf("out = %+v cut = %v", out, cut)
	}
}

// ---- Deribit

func TestDeribitTrades(t *testing.T) {
	f, d := newFake(t)
	f.answers["private/get_user_trades_by_currency_and_time"] = fmt.Sprintf(`{"has_more":false,"trades":[
		{"trade_id":"T1","order_id":"O1","instrument_name":"BTC-27JUN25-100000-C","direction":"sell","price":0.01,"amount":0.5,
		 "fee":0.0001,"fee_currency":"BTC","liquidity":"M","index_price":99000,"label":"bossmcp-x","profit_loss":0.002,"timestamp":%d},
		{"trade_id":"T2","order_id":"O2","instrument_name":"BTC-27JUN25-100000-C","direction":"buy","price":0.02,"amount":0.5,
		 "fee":-0.00002,"fee_currency":"BTC","liquidity":"T","timestamp":%d}]}`, t0.UnixMilli(), t0.UnixMilli()-1000)
	page, err := d.Trades(context.Background(), hq(7))
	if err != nil {
		t.Fatal(err)
	}
	// One request per currency, never "any"; each carries the window.
	var cur []string
	for _, c := range f.calls {
		if c.Method == "private/get_user_trades_by_currency_and_time" {
			cur = append(cur, c.Params["currency"].(string))
			if c.Params["kind"] != "option" || c.Params["sorting"] != "desc" || c.Params["end_timestamp"] != float64(t0.UnixMilli()) {
				t.Fatalf("params = %v", c.Params)
			}
		}
	}
	if strings.Join(cur, ",") != "BTC,ETH,USDC,USDT" {
		t.Fatalf("currencies = %v", cur)
	}
	// The fake answers every currency alike; repeats collapse by trade_id.
	if len(page.Trades) != 2 {
		t.Fatalf("trades = %+v", page.Trades)
	}
	x := page.Trades[0]
	if x.ID != "T1" || x.Liquidity != "maker" || x.Fee != 0.0001 || x.RealizedPL == nil || *x.RealizedPL != 0.002 || x.PLCurrency != "BTC" || x.Label != "bossmcp-x" {
		t.Fatalf("T1 = %+v", x)
	}
	if y := page.Trades[1]; y.Fee != -0.00002 || y.Liquidity != "taker" || y.RealizedPL != nil {
		t.Fatalf("T2 = %+v", y)
	}
}

func TestDeribitTradesByInstrumentPages(t *testing.T) {
	f, d := newFake(t)
	f.answers["private/get_user_trades_by_instrument_and_time"] = `{"has_more":false,"trades":[]}`
	if _, err := d.Trades(context.Background(), HistoryQuery{Start: t0.Add(-time.Hour), End: t0, Instrument: inst, Limit: 10}); err != nil {
		t.Fatal(err)
	}
	c := f.calls[len(f.calls)-1]
	if c.Method != "private/get_user_trades_by_instrument_and_time" || c.Params["instrument_name"] != inst {
		t.Fatalf("call = %+v", c)
	}
}

func TestDeribitSettlements(t *testing.T) {
	f, d := newFake(t)
	f.answers["private/get_settlement_history_by_currency"] = fmt.Sprintf(`{"continuation":"none","settlements":[
		{"type":"delivery","timestamp":%d,"instrument_name":"BTC-20OCT26-100000-C","position":-0.5,"profit_loss":0.003,"index_price":99000},
		{"type":"delivery","timestamp":1000000000000,"instrument_name":"BTC-OLD","position":1,"profit_loss":9,"index_price":1}]}`, t0.UnixMilli())
	page, err := d.Settlements(context.Background(), hq(7))
	if err != nil {
		t.Fatal(err)
	}
	// The row older than the window is dropped, not returned.
	if len(page.Settlements) != 4 { // the fake answers each of the 4 currencies alike
		t.Fatalf("settlements = %+v", page.Settlements)
	}
	s := page.Settlements[0]
	if s.Instrument != "BTC-20OCT26-100000-C" || s.RealizedPL != 0.003 || s.Position != -0.5 || s.SettlementPrice != 99000 || s.Type != "delivery" {
		t.Fatalf("s = %+v", s)
	}
}

// ---- OKX

type okxFake struct {
	mu       sync.Mutex
	requests []*http.Request
	pages    map[string][]string // path -> bodies, one per call
}

func (f *okxFake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, r)
	p := strings.TrimPrefix(r.URL.Path, "/api/v5/")
	n := 0
	for _, q := range f.requests {
		if q.URL.Path == r.URL.Path {
			n++
		}
	}
	bodies := f.pages[p]
	if n > len(bodies) {
		w.Write([]byte(`{"code":"0","msg":"","data":[]}`))
		return
	}
	w.Write([]byte(bodies[n-1]))
}

func okxRows(n int, first int) string {
	var rows []string
	for i := 0; i < n; i++ {
		id := first - i
		rows = append(rows, fmt.Sprintf(`{"instId":"BTC-USD-261030-100000-C","tradeId":"t%d","ordId":"o%d","billId":"%d","clOrdId":"c","fillPx":"0.01","fillSz":"1","side":"buy","fee":"-0.0002","feeCcy":"BTC","ts":"%d","execType":"M","fillIdxPx":"99000","fillPnl":""}`, id, id, id, t0.UnixMilli()-int64(i)))
	}
	return `{"code":"0","msg":"","data":[` + strings.Join(rows, ",") + `]}`
}

func TestOKXSignsAndReadsFills(t *testing.T) {
	f := &okxFake{pages: map[string][]string{"trade/fills-history": {okxRows(100, 1000), okxRows(3, 900)}}}
	srv := httptest.NewServer(f)
	defer srv.Close()
	o := newOKX(srv.URL, true, secrets.Credential{APIKey: "KEY", Secret: "SECRET", Passphrase: "PASS"})
	o.now = func() time.Time { return t0 }

	page, err := o.Trades(context.Background(), HistoryQuery{Start: t0.AddDate(0, 0, -7), End: t0, Limit: 500})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Trades) != 103 || page.Truncated {
		t.Fatalf("got %d trades, truncated %v", len(page.Trades), page.Truncated)
	}
	x := page.Trades[0]
	if x.Fee != 0.0002 || x.FeeCurrency != "BTC" || x.Liquidity != "maker" || x.RealizedPL != nil || x.Side != "buy" {
		t.Fatalf("trade = %+v (OKX's negative fee is a charge: Fee must be positive)", x)
	}

	r := f.requests[0]
	ts := t0.Format("2006-01-02T15:04:05.000Z")
	mac := hmac.New(sha256.New, []byte("SECRET"))
	mac.Write([]byte(ts + "GET" + r.URL.RequestURI()))
	want := base64.StdEncoding.EncodeToString(mac.Sum(nil))
	if r.Header.Get("OK-ACCESS-SIGN") != want || r.Header.Get("OK-ACCESS-KEY") != "KEY" ||
		r.Header.Get("OK-ACCESS-PASSPHRASE") != "PASS" || r.Header.Get("OK-ACCESS-TIMESTAMP") != ts {
		t.Fatalf("headers = %v", r.Header)
	}
	if r.Header.Get("x-simulated-trading") != "1" {
		t.Fatalf("demo header missing on a testnet account")
	}
	if q := r.URL.Query(); q.Get("instType") != "OPTION" || q.Get("after") != "" {
		t.Fatalf("first query = %v", q)
	}
	if q := f.requests[1].URL.Query(); q.Get("after") != "901" {
		t.Fatalf("second page must continue after the last billId: %v", q)
	}
	for _, q := range f.requests {
		if strings.Contains(q.URL.String(), "SECRET") {
			t.Fatal("secret in URL")
		}
	}
}

func TestOKXMainnetHasNoDemoHeaderAndErrors(t *testing.T) {
	f := &okxFake{pages: map[string][]string{"trade/fills-history": {`{"code":"50111","msg":"Invalid OK-ACCESS-KEY","data":[]}`}}}
	srv := httptest.NewServer(f)
	defer srv.Close()
	o := newOKX(srv.URL, false, secrets.Credential{APIKey: "KEY", Secret: "SECRET", Passphrase: "PASS"})
	_, err := o.Trades(context.Background(), hq(1))
	ve, ok := err.(*Error)
	if !ok || ve.Venue != "okx" || ve.Code != "50111" {
		t.Fatalf("err = %v", err)
	}
	if f.requests[0].Header.Get("x-simulated-trading") != "" {
		t.Fatal("mainnet request marked as simulated")
	}
}

func TestOKXSettlements(t *testing.T) {
	f := &okxFake{pages: map[string][]string{"account/bills-archive": {`{"code":"0","msg":"","data":[
		{"billId":"77","instId":"BTC-USD-261030-100000-C","ts":"` + strconv.FormatInt(t0.UnixMilli(), 10) + `","pnl":"0.004","fee":"-0.0001","ccy":"btc","sz":"2","px":"99000","subType":"5"}]}`}}}
	srv := httptest.NewServer(f)
	defer srv.Close()
	o := newOKX(srv.URL, false, secrets.Credential{APIKey: "K", Secret: "S", Passphrase: "P"})
	page, err := o.Settlements(context.Background(), hq(7))
	if err != nil {
		t.Fatal(err)
	}
	s := page.Settlements[0]
	if s.RealizedPL != 0.004 || s.Fee != 0.0001 || s.Currency != "BTC" || s.Detail != "5" || s.Type != "delivery" {
		t.Fatalf("s = %+v", s)
	}
	if q := f.requests[0].URL.Query(); q.Get("type") != "3" || q.Get("instType") != "OPTION" {
		t.Fatalf("query = %v", q)
	}
}

// ---- Bybit

func TestBybitSignsAndSlicesWindowsToSevenDays(t *testing.T) {
	var mu sync.Mutex
	var reqs []*http.Request
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		reqs = append(reqs, r)
		n := len(reqs)
		mu.Unlock()
		if n == 1 {
			w.Write([]byte(`{"retCode":0,"retMsg":"OK","result":{"nextPageCursor":"","list":[
				{"symbol":"BTC-27JUN25-100000-C-USDT","execId":"e1","orderId":"o1","orderLinkId":"lnk","side":"Sell","execPrice":"150","execQty":"0.1","execFee":"0.5","execTime":"` + strconv.FormatInt(t0.UnixMilli(), 10) + `","isMaker":false,"execType":"Trade"},
				{"symbol":"BTC-27JUN25-100000-C-USDT","execId":"e2","orderId":"o2","side":"Buy","execPrice":"1","execQty":"1","execFee":"0","execTime":"1","isMaker":true,"execType":"Funding"}]}}`))
			return
		}
		w.Write([]byte(`{"retCode":0,"retMsg":"OK","result":{"list":[]}}`))
	}))
	defer srv.Close()
	b := newBybit(srv.URL, secrets.Credential{APIKey: "KEY", Secret: "SECRET"})
	b.now = func() time.Time { return t0 }

	page, err := b.Trades(context.Background(), hq(20)) // 20 days: three slices
	if err != nil {
		t.Fatal(err)
	}
	if len(reqs) != 3 {
		t.Fatalf("%d requests for a 20-day window, want 3 slices of at most 7 days", len(reqs))
	}
	for _, r := range reqs {
		q := r.URL.Query()
		s, _ := strconv.ParseInt(q.Get("startTime"), 10, 64)
		e, _ := strconv.ParseInt(q.Get("endTime"), 10, 64)
		if e-s > 7*24*3600*1000 || q.Get("category") != "option" {
			t.Fatalf("slice %v exceeds Bybit's 7 days", q)
		}
	}
	if len(page.Trades) != 1 {
		t.Fatalf("non-trade rows must be dropped: %+v", page.Trades)
	}
	x := page.Trades[0]
	if x.Side != "sell" || x.Liquidity != "taker" || x.Fee != 0.5 || x.FeeCurrency != "USDT" || x.Label != "lnk" || x.Price != 150 {
		t.Fatalf("trade = %+v", x)
	}

	r := reqs[0]
	mac := hmac.New(sha256.New, []byte("SECRET"))
	mac.Write([]byte(strconv.FormatInt(t0.UnixMilli(), 10) + "KEY" + "5000" + r.URL.RawQuery))
	if r.Header.Get("X-BAPI-SIGN") != hex.EncodeToString(mac.Sum(nil)) || r.Header.Get("X-BAPI-API-KEY") != "KEY" || r.Header.Get("X-BAPI-RECV-WINDOW") != "5000" {
		t.Fatalf("headers = %v", r.Header)
	}
}

func TestBybitErrorAndSettlements(t *testing.T) {
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n++
		if strings.Contains(r.URL.Path, "execution") {
			w.Write([]byte(`{"retCode":10003,"retMsg":"API key is invalid.","result":{}}`))
			return
		}
		w.Write([]byte(`{"retCode":0,"retMsg":"OK","result":{"nextPageCursor":"","list":[
			{"deliveryTime":"` + strconv.FormatInt(t0.UnixMilli(), 10) + `","symbol":"BTC-20OCT26-100000-C-USDT","side":"Sell","position":"0.3","deliveryPrice":"99000","fee":"0.2","deliveryRpl":"-12.5"},
			{"deliveryTime":"1000","symbol":"OLD","side":"Buy","position":"1","deliveryPrice":"1","fee":"0","deliveryRpl":"99"}]}}`))
	}))
	defer srv.Close()
	b := newBybit(srv.URL, secrets.Credential{APIKey: "K", Secret: "S"})
	_, err := b.Trades(context.Background(), hq(1))
	if ve, ok := err.(*Error); !ok || ve.Venue != "bybit" || ve.Code != "10003" {
		t.Fatalf("err = %v", err)
	}
	page, err := b.Settlements(context.Background(), hq(7))
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Settlements) != 1 {
		t.Fatalf("settlements = %+v", page.Settlements)
	}
	s := page.Settlements[0]
	if s.Position != -0.3 || s.RealizedPL != -12.5 || s.Fee != 0.2 || s.Currency != "USDT" || s.SettlementPrice != 99000 {
		t.Fatalf("s = %+v", s)
	}
}
