package venue

import (
	"context"
	"errors"
	"math"
	"time"

	api "github.com/OptionsBoss/boss-api"

	"github.com/OptionsBoss/bossmcp/internal/secrets"
)

// QuoteSource is where a preview gets the live book: the BOSS site's
// /api/v1/quote (internal/site).
type QuoteSource interface {
	Quote(ctx context.Context, exchange, instrument string) (api.Quote, error)
}

// Preview is what the human sees before approving an order (PROMPT.md
// §5.3 step 2, D1 "preview sempre"): the order as it will be sent, and --
// when BOSS has live data for the instrument -- how it compares to the
// book and what it is estimated to cost.
type Preview struct {
	Venue      string  `json:"venue"`
	Network    string  `json:"network"`
	Instrument string  `json:"instrument"`
	Side       Side    `json:"side"`
	Amount     float64 `json:"amount"`
	LimitPrice float64 `json:"limit_price"`
	PriceUnit  string  `json:"price_unit"`
	Market     *Market `json:"market,omitempty"`
	// MarketUnavailable says why Market is missing.
	MarketUnavailable string `json:"market_unavailable,omitempty"`
}

// Market compares the order with BOSS's live book. Prices are in the
// order's own unit (PriceUnit); every *USD figure is converted with the
// same multiplier cmd/ingest used to convert the book to USD in the first
// place (internal/exchange/deribit: coin price x underlying_price, which
// the site's API hands back as underlying_usd), so the two never disagree
// on what a coin price is worth.
type Market struct {
	AsOf       time.Time `json:"as_of"`
	Stale      bool      `json:"stale,omitempty"`
	Underlying float64   `json:"underlying_usd"`
	Bid        float64   `json:"bid"`
	Ask        float64   `json:"ask"`
	Mid        float64   `json:"mid"`
	BidSize    float64   `json:"bid_size"`
	AskSize    float64   `json:"ask_size"`
	// Crosses: the limit reaches the other side of the book, so the order
	// executes now, as a taker, at the touch -- up to the size there.
	Crosses      bool    `json:"crosses"`
	ExpectedFill float64 `json:"expected_fill_price"`
	PremiumUSD   float64 `json:"premium_usd"`
	// VsMidUSD is what the order gives up relative to the mid, in USD;
	// positive is worse for the trader (paying above mid / selling below).
	VsMidUSD float64 `json:"vs_mid_usd"`
	FeeUSD   float64 `json:"fee_usd"`
	// TotalUSD: paid for a buy (premium + fee), received for a sell
	// (premium - fee).
	TotalUSD float64 `json:"total_usd"`
	// WorstTotalUSD is TotalUSD if the whole order filled at its limit
	// instead of at the touch: what an order larger than the size there, or
	// a book that moves before it arrives, can really cost. The same as
	// TotalUSD for one that doesn't cross.
	WorstTotalUSD float64 `json:"worst_total_usd"`
}

// staleAfter is how old a quote can be before the preview flags it. Live
// options books on these venues tick every second or so; a quote this old
// means ingest is stalled or the instrument is dead.
const staleAfter = 2 * time.Minute

// BuildPreview prices r against src's live book. A testnet order never
// gets Market, and never even asks the site: BOSS's data is mainnet's, and
// a testnet book has different prices (PROMPT.md §0), so comparing the two
// would be worse than nothing.
func BuildPreview(ctx context.Context, src QuoteSource, venueName string, network secrets.Network, r OrderRequest, unit string, now time.Time) Preview {
	pv := Preview{
		Venue: venueName, Network: string(network), Instrument: r.Instrument, Side: r.Side,
		Amount: r.Amount, LimitPrice: r.Price, PriceUnit: unit,
	}
	switch {
	case network == secrets.Testnet:
		pv.MarketUnavailable = "testnet order: BOSS's market data is mainnet's, so there is no book to compare against"
		return pv
	case src == nil:
		pv.MarketUnavailable = "no market data source configured"
		return pv
	}
	q, err := src.Quote(ctx, venueName, r.Instrument)
	var ce *api.Error
	switch {
	case errors.As(err, &ce) && ce.Code == api.CodeNotFound:
		pv.MarketUnavailable = "BOSS has no live quote for this instrument"
		return pv
	case err != nil:
		pv.MarketUnavailable = "could not reach the BOSS site for a quote: " + err.Error()
		return pv
	case q.Underlying <= 0:
		pv.MarketUnavailable = "no underlying price for this instrument"
		return pv
	}
	// USD per unit of price: the coin's USD value for an inverse option,
	// 1 for one already priced in a USD stablecoin.
	usd := q.Underlying
	if IsUSD(unit) {
		usd = 1
	}
	m := &Market{
		AsOf: q.UpdatedAt, Stale: now.Sub(q.UpdatedAt) > staleAfter, Underlying: q.Underlying,
		Bid: q.Bid / usd, Ask: q.Ask / usd, Mid: q.Mid / usd, BidSize: q.BidSize, AskSize: q.AskSize,
	}
	m.ExpectedFill = r.Price
	switch {
	case r.Side == Buy && q.Ask > 0 && r.Price >= m.Ask:
		m.Crosses, m.ExpectedFill = true, m.Ask
	case r.Side == Sell && q.Bid > 0 && r.Price <= m.Bid:
		m.Crosses, m.ExpectedFill = true, m.Bid
	}
	fillUSD := m.ExpectedFill * usd
	m.PremiumUSD = fillUSD * r.Amount
	m.VsMidUSD = (m.ExpectedFill - m.Mid) * usd * r.Amount
	if r.Side == Sell {
		m.VsMidUSD = -m.VsMidUSD
	}
	// The venue's schedule as the site quotes it: min(rate x underlying,
	// cap x premium) per contract.
	total := func(priceUSD float64) (fee, total float64) {
		fee = math.Min(q.FeeRate*q.Underlying, q.FeeCap*priceUSD) * r.Amount
		if r.Side == Buy {
			return fee, priceUSD*r.Amount + fee
		}
		return fee, priceUSD*r.Amount - fee
	}
	m.FeeUSD, m.TotalUSD = total(fillUSD)
	_, m.WorstTotalUSD = total(r.Price * usd)
	pv.Market = m
	return pv
}

// IsUSD reports whether a price unit is a dollar (or dollar stablecoin),
// i.e. a USD figure needs no conversion to it.
func IsUSD(unit string) bool { return unit == "USD" || unit == "USDC" || unit == "USDT" }
