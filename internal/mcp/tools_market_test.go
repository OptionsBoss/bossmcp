package mcp

import (
	"fmt"
	"math"
	"testing"
	"time"

	"github.com/trumae/goboss/internal/api"
	"github.com/trumae/goboss/internal/domain"
	"github.com/trumae/goboss/internal/pool"
)

// chainPool: deribit BTC, one expiry, strikes 90k..110k every 5k (calls),
// forward $100,000; each call's book is (strike/1e6) BTC bid, +0.001 ask,
// stored in USD the way ingest stores it (coin x underlying).
func chainPool(now time.Time) (*pool.Pool, time.Time) {
	p := pool.New()
	exp := now.Add(72 * time.Hour)
	for k := 90000.0; k <= 110000; k += 5000 {
		bid := k / 1e6 / 10 // 0.009 .. 0.011 BTC
		p.Ingest(&domain.OptionQuote{
			Exchange: "deribit", Currency: "BTC", Instrument: "BTC-X-" + time.Duration(k).String() + "-C",
			Right: domain.Call, Strike: k, Expiry: exp,
			Bid: bid * 100000, Ask: (bid + 0.001) * 100000, Cost: (bid + 0.0005) * 100000,
			BidSize: 2, AskSize: 3, IV: 50, Underlying: 100000, IndexPrice: 99900, UpdatedAt: now,
		})
	}
	return p, exp
}

func TestMarketTools(t *testing.T) {
	now := time.Now()
	p, exp := chainPool(now)
	cs := connectWith(t, Config{Version: "test", Lang: "en", Site: newSite(t, p)})

	var ms marketsOut
	call(t, cs, "market_list_markets", nil, &ms)
	if len(ms.Markets) != 1 || ms.Markets[0].Venue != "deribit" || !ms.Markets[0].TradingSupported || ms.Note == "" {
		t.Fatalf("markets = %+v", ms)
	}

	var ex expiriesOut
	call(t, cs, "market_list_expiries", map[string]any{"venue": "deribit", "currency": "BTC"}, &ex)
	date := exp.UTC().Format("2006-01-02")
	if len(ex.Expiries) != 1 || ex.Expiries[0].Date != date || ex.Expiries[0].Strikes != 5 {
		t.Fatalf("expiries = %+v", ex)
	}

	var ch chainOut
	call(t, cs, "market_get_chain", map[string]any{"venue": "deribit", "currency": "BTC", "expiry": date, "strikes_around": 1}, &ch)
	if len(ch.Rows) != 2 || ch.OmittedRows != 3 || ch.Rows[0].Strike != 95000 || ch.Rows[1].Strike != 100000 {
		t.Fatalf("chain around the 100k forward = %+v", ch.Rows)
	}
	// 100k call: bid 0.010 BTC = $1,000 at a $100,000 underlying; back in
	// BTC for the order, USD alongside.
	c := ch.Rows[1].Call
	if c.PriceUnit != "BTC" || !near(c.Bid, 0.010) || !near(c.Ask, 0.011) || !near(c.BidUSD, 1000) || c.IV != 50 {
		t.Fatalf("100k call = %+v", c)
	}

	var q quoteOut
	call(t, cs, "market_get_quote", map[string]any{"venue": "deribit", "instrument": c.Instrument}, &q)
	if q.Instrument != c.Instrument || !near(q.Mid, 0.0105) || q.UnderlyingUSD != 100000 {
		t.Fatalf("quote = %+v", q)
	}
	if code := callErr(t, cs, "market_get_quote", map[string]any{"venue": "deribit", "instrument": "BTC-NOPE"}); code != CodeNotFound {
		t.Fatalf("unknown instrument: %q", code)
	}
	callInvalid(t, cs, "market_get_chain", map[string]any{"venue": "deribit", "currency": "BTC", "expiry": date, "strikes_around": 500})
}

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func TestNearForward(t *testing.T) {
	var rows []api.ChainRow
	for k := 1.0; k <= 10; k++ {
		rows = append(rows, api.ChainRow{Strike: k})
	}
	strikes := func(rs []api.ChainRow) (out []float64) {
		for _, r := range rs {
			out = append(out, r.Strike)
		}
		return
	}
	for _, c := range []struct {
		fwd  float64
		n    int
		want []float64
	}{
		{5.5, 2, []float64{4, 5, 6, 7}},
		{1, 2, []float64{1, 2, 3, 4}},   // clamped low: filled from above
		{10, 2, []float64{7, 8, 9, 10}}, // clamped high: filled from below
		{0, 1, []float64{5, 6}},         // no forward: the middle
		{5, 20, []float64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}},
	} {
		if got := strikes(nearForward(rows, c.fwd, c.n)); fmt.Sprint(got) != fmt.Sprint(c.want) {
			t.Errorf("fwd %v n %d: %v, want %v", c.fwd, c.n, got, c.want)
		}
	}
}

func TestStatus(t *testing.T) {
	f := newTradingFixture(t, approve)
	var st statusOut
	call(t, f.cs, "bossmcp_status", nil, &st)
	if len(st.OrdersAllowedOn) != 1 || st.OrdersAllowedOn[0] != "testnet" || st.ConsentTimeoutSeconds != 30 || !st.SiteReachable {
		t.Fatalf("status = %+v", st)
	}
	var deribit, okx statusVenue
	for _, v := range st.Venues {
		switch v.Venue {
		case "deribit":
			deribit = v
		case "okx":
			okx = v
		}
	}
	if !deribit.TradingSupported || deribit.DefaultAccount == nil || deribit.DefaultAccount.AccountName != "main" ||
		okx.TradingSupported || okx.DefaultAccount != nil {
		t.Fatalf("venues = %+v", st.Venues)
	}

	f.trading.AllowMainnetOrders = true
	call(t, f.cs, "bossmcp_status", nil, &st)
	if len(st.OrdersAllowedOn) != 2 {
		t.Fatalf("mainnet allowed but status says %v", st.OrdersAllowedOn)
	}
}
