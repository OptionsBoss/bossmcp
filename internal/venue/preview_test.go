package venue

import (
	"context"
	"errors"
	"math"
	"testing"
	"time"

	api "github.com/OptionsBoss/boss-api"

	"github.com/OptionsBoss/bossmcp/internal/secrets"
)

const inst = "BTC-27JUN25-100000-C"

// fakeSource serves one Deribit BTC call the way the site's API does:
// USD prices = coin price x underlying_price (cmd/ingest's conversion).
// Book: 0.0120 / 0.0130 BTC with BTC's forward at $100,000, i.e.
// $1,200 / $1,300, mid $1,250.
type fakeSource struct {
	q     api.Quote
	err   error
	calls int
}

func (f *fakeSource) Quote(_ context.Context, exchange, instrument string) (api.Quote, error) {
	f.calls++
	if f.err != nil {
		return api.Quote{}, f.err
	}
	if exchange != f.q.Exchange || instrument != f.q.Instrument {
		return api.Quote{}, &api.Error{Code: api.CodeNotFound, Message: "no live quote"}
	}
	return f.q, nil
}

func fixtureSource(now time.Time, bidCoin, askCoin float64) *fakeSource {
	const und = 100000
	return &fakeSource{q: api.Quote{
		Exchange: "deribit", Currency: "BTC", Instrument: inst, Right: "call", Strike: 100000,
		Bid: bidCoin * und, Ask: askCoin * und, Mid: (bidCoin + askCoin) / 2 * und,
		BidSize: 5, AskSize: 3, Underlying: und, IndexPrice: 99900, UpdatedAt: now,
		FeeRate: 0.0003, FeeCap: 0.125, // Deribit's schedule, as the site quotes it
	}}
}

func near(a, b float64) bool { return math.Abs(a-b) < 1e-6 }

// Every expected number below is worked by hand from the fixture, with
// Deribit's fee = min(0.03% x underlying, 12.5% x premium) per 1 BTC
// contract (domain.TradingFee), scaled by amount.
func TestPreviewHandComputed(t *testing.T) {
	now := time.Now()
	p := fixtureSource(now, 0.0120, 0.0130)
	cases := []struct {
		name                             string
		side                             Side
		amount, price                    float64
		crosses                          bool
		fill, premium, vsMid, fee, total float64
	}{
		// Resting at mid: 0.0125 x 100k x 0.5 = 625; fee min(30, 156.25)=30 x 0.5 = 15.
		{"buy at mid rests", Buy, 0.5, 0.0125, false, 0.0125, 625, 0, 15, 640},
		// Limit above ask fills at the ask: 0.0130 x 100k x 0.5 = 650;
		// (0.0130-0.0125) x 100k x 0.5 = 25 over mid.
		{"buy through ask fills at ask", Buy, 0.5, 0.0140, true, 0.0130, 650, 25, 15, 665},
		// Sell 1 below bid fills at the bid: 1200 received, 50 under mid,
		// fee 30, net 1170.
		{"sell through bid fills at bid", Sell, 1, 0.0110, true, 0.0120, 1200, 50, 30, 1170},
		// Sell resting above mid: gives up nothing vs mid (negative).
		{"sell above mid rests", Sell, 1, 0.0128, false, 0.0128, 1280, -30, 30, 1250},
	}
	for _, c := range cases {
		pv := BuildPreview(context.Background(), p, "deribit", secrets.Mainnet, OrderRequest{Instrument: inst, Side: c.side, Amount: c.amount, Price: c.price}, "BTC", now)
		m := pv.Market
		if m == nil {
			t.Fatalf("%s: no market: %s", c.name, pv.MarketUnavailable)
		}
		if m.Crosses != c.crosses || !near(m.ExpectedFill, c.fill) || !near(m.PremiumUSD, c.premium) ||
			!near(m.VsMidUSD, c.vsMid) || !near(m.FeeUSD, c.fee) || !near(m.TotalUSD, c.total) {
			t.Errorf("%s: got %+v", c.name, *m)
		}
		if !near(m.Bid, 0.0120) || !near(m.Ask, 0.0130) || !near(m.Mid, 0.0125) {
			t.Errorf("%s: book not converted back to BTC: %+v", c.name, *m)
		}
	}
}

// A deep OTM option: the 12.5%-of-premium cap binds instead of 0.03% of
// the underlying. Ask 0.0002 BTC = $20; fee min(30, 2.50) = 2.50.
func TestPreviewFeeCapOnCheapOption(t *testing.T) {
	now := time.Now()
	p := fixtureSource(now, 0.0001, 0.0002)
	pv := BuildPreview(context.Background(), p, "deribit", secrets.Mainnet, OrderRequest{Instrument: inst, Side: Buy, Amount: 1, Price: 0.0002}, "BTC", now)
	if pv.Market == nil || !near(pv.Market.FeeUSD, 2.5) || !near(pv.Market.TotalUSD, 22.5) {
		t.Fatalf("got %+v", pv.Market)
	}
}

func TestPreviewWithoutMarket(t *testing.T) {
	now := time.Now()
	p := fixtureSource(now, 0.0120, 0.0130)
	order := OrderRequest{Instrument: inst, Side: Buy, Amount: 1, Price: 0.0125}
	if pv := BuildPreview(context.Background(), p, "deribit", secrets.Testnet, order, "BTC", now); pv.Market != nil || pv.MarketUnavailable == "" || p.calls != 0 {
		t.Error("testnet order compared against mainnet data, or asked the site at all")
	}
	if pv := BuildPreview(context.Background(), nil, "deribit", secrets.Mainnet, order, "BTC", now); pv.Market != nil {
		t.Error("market without a pool")
	}
	other := order
	other.Instrument = "BTC-27JUN25-200000-C"
	if pv := BuildPreview(context.Background(), p, "deribit", secrets.Mainnet, other, "BTC", now); pv.Market != nil {
		t.Error("market for an instrument BOSS doesn't have")
	}
	if pv := BuildPreview(context.Background(), p, "deribit", secrets.Mainnet, order, "BTC", now.Add(5*time.Minute)); pv.Market == nil || !pv.Market.Stale {
		t.Error("five-minute-old quote not flagged stale")
	}
	down := &fakeSource{err: errors.New("connection refused")}
	if pv := BuildPreview(context.Background(), down, "deribit", secrets.Mainnet, order, "BTC", now); pv.Market != nil || pv.MarketUnavailable == "" {
		t.Error("site down produced a market")
	}
}

// What the order costs if it all fills at its limit. Buy 0.5 up to 0.0140:
// 0.0140 x 100k x 0.5 = 700 + fee 15 = 715, against 665 at the ask. Sell 1
// down to 0.0110: 1100 - 30 = 1070, against 1170. A resting order has one
// price: 640 both ways.
func TestPreviewWorstCaseAtLimit(t *testing.T) {
	now := time.Now()
	p := fixtureSource(now, 0.0120, 0.0130)
	for _, c := range []struct {
		side                        Side
		amount, price, total, worst float64
	}{{Buy, 0.5, 0.0140, 665, 715}, {Sell, 1, 0.0110, 1170, 1070}, {Buy, 0.5, 0.0125, 640, 640}} {
		m := BuildPreview(context.Background(), p, "deribit", secrets.Mainnet, OrderRequest{Instrument: inst, Side: c.side, Amount: c.amount, Price: c.price}, "BTC", now).Market
		if m == nil || !near(m.TotalUSD, c.total) || !near(m.WorstTotalUSD, c.worst) {
			t.Errorf("%s at %v: %+v, want %v / %v", c.side, c.price, m, c.total, c.worst)
		}
	}
}
