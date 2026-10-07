package mcp

import (
	"cmp"
	"context"
	"math"
	"net/url"
	"slices"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/trumae/goboss/internal/api"

	"github.com/trumae/goboss/bossmcp/internal/secrets"
	"github.com/trumae/goboss/bossmcp/internal/site"
	"github.com/trumae/goboss/bossmcp/internal/venue"
)

// Market tools: what the agent needs to name an instrument and price an
// order -- the venues and currencies BOSS tracks, their expiries, an
// expiry's chain, one instrument's quote -- read live from the site's API
// (PROMPT.md §0: everything from trumae.tech). Read-only, no consent.
//
// BOSS's market data is the venues' mainnet. Testnet usually lists the
// same instrument names but trades at its own prices, so these are a map
// of what exists, not a quote for a testnet fill; every description says
// so.

const marketNote = "Market data is from the venue's MAINNET (via the BOSS site). Testnet lists the same kind of instruments but at different prices -- use these to find instrument names and sensible levels, and confirm prices with the user before a testnet order."

// marketQuote is one instrument as the agent should read it: prices in
// the unit an order takes (PriceUnit) next to USD, and how old it is.
type marketQuote struct {
	Instrument string  `json:"instrument"`
	Right      string  `json:"right"`
	Strike     float64 `json:"strike"`
	PriceUnit  string  `json:"price_unit,omitempty" jsonschema:"unit of bid/ask/mid/mark, the one venue_place_order's price takes; empty when only USD is known for this venue"`
	Bid        float64 `json:"bid,omitempty"`
	Ask        float64 `json:"ask,omitempty"`
	Mid        float64 `json:"mid,omitempty"`
	Mark       float64 `json:"mark,omitempty"`
	BidUSD     float64 `json:"bid_usd"`
	AskUSD     float64 `json:"ask_usd"`
	MidUSD     float64 `json:"mid_usd"`
	BidSize    float64 `json:"bid_size"`
	AskSize    float64 `json:"ask_size"`
	IV         float64 `json:"iv,omitempty" jsonschema:"implied volatility, percent"`
	AgeSeconds float64 `json:"age_seconds"`
}

func toMarketQuote(venueName string, q api.Quote, now time.Time) marketQuote {
	m := marketQuote{
		Instrument: q.Instrument, Right: q.Right, Strike: q.Strike,
		BidUSD: q.Bid, AskUSD: q.Ask, MidUSD: q.Mid, BidSize: q.BidSize, AskSize: q.AskSize, IV: q.IV,
		AgeSeconds: math.Round(now.Sub(q.UpdatedAt).Seconds()),
	}
	// Back to the order's unit with the same multiplier ingest used to
	// get to USD (venue.BuildPreview does the same).
	if unit := venue.PriceUnit(venueName, q.Instrument); unit != "" && q.Underlying > 0 {
		per := q.Underlying
		if venue.IsUSD(unit) {
			per = 1
		}
		m.PriceUnit = unit
		m.Bid, m.Ask, m.Mid, m.Mark = q.Bid/per, q.Ask/per, q.Mid/per, q.Mark/per
	}
	return m
}

type marketsOut struct {
	Markets []marketOut `json:"markets"`
	Note    string      `json:"note"`
}

type marketOut struct {
	Venue      string   `json:"venue"`
	Currencies []string `json:"currencies"`
	// TradingSupported: BOSSMCP can place orders here (with an account).
	TradingSupported bool `json:"trading_supported"`
}

type expiriesIn struct {
	Venue    string `json:"venue"`
	Currency string `json:"currency" jsonschema:"underlying, e.g. BTC or ETH (market_list_markets lists them)"`
}

type expiryOut struct {
	Date         string  `json:"date" jsonschema:"YYYY-MM-DD; pass to market_get_chain"`
	DaysToExpiry float64 `json:"days_to_expiry"`
	ForwardUSD   float64 `json:"forward_usd"`
	Strikes      int     `json:"strikes"`
}

type expiriesOut struct {
	Venue    string      `json:"venue"`
	Currency string      `json:"currency"`
	IndexUSD float64     `json:"index_usd"`
	Expiries []expiryOut `json:"expiries"`
	Note     string      `json:"note"`
}

type chainIn struct {
	Venue    string `json:"venue"`
	Currency string `json:"currency"`
	Expiry   string `json:"expiry" jsonschema:"YYYY-MM-DD, from market_list_expiries"`
	// The whole chain can be 100+ strikes; the agent rarely needs more
	// than the ones around the money.
	StrikesAround int `json:"strikes_around,omitempty" jsonschema:"strikes to return on each side of the forward; default 6"`
}

type chainRowOut struct {
	Strike float64      `json:"strike"`
	Call   *marketQuote `json:"call,omitempty"`
	Put    *marketQuote `json:"put,omitempty"`
}

type chainOut struct {
	Venue       string        `json:"venue"`
	Currency    string        `json:"currency"`
	Date        string        `json:"date"`
	ForwardUSD  float64       `json:"forward_usd"`
	IndexUSD    float64       `json:"index_usd"`
	Rows        []chainRowOut `json:"rows"`
	OmittedRows int           `json:"omitted_rows" jsonschema:"strikes further from the forward than strikes_around; ask for more if needed"`
	URL         string        `json:"url" jsonschema:"the venue/underlying's dashboard on the BOSS site, opened on this expiry"`
	Note        string        `json:"note"`
}

type quoteIn struct {
	Venue      string `json:"venue"`
	Instrument string `json:"instrument" jsonschema:"venue instrument name, e.g. BTC-27JUN25-100000-C"`
}

type quoteOut struct {
	marketQuote
	Venue         string  `json:"venue"`
	UnderlyingUSD float64 `json:"underlying_usd"`
	Note          string  `json:"note"`
}

func addMarketTools(s *sdk.Server, src *site.Client, defLang string, env *toolEnv) {
	ro := &sdk.ToolAnnotations{ReadOnlyHint: true}
	l := newLinks(src)
	venueField := edits{"venue": oneOf(secrets.Venues...)}

	addTool(s, env, &sdk.Tool{Name: "market_list_markets", Annotations: ro,
		Description: "List the venues and underlyings BOSS has live option data for, and which venues BOSSMCP can trade on. " + marketNote},
		func(ctx context.Context, _ *sdk.CallToolRequest, _ struct{}) (*sdk.CallToolResult, marketsOut, error) {
			ms, err := src.Markets(ctx)
			if err != nil {
				return nil, marketsOut{}, siteErr(err)
			}
			out := marketsOut{Markets: []marketOut{}, Note: marketNote}
			for _, m := range ms {
				out.Markets = append(out.Markets, marketOut{Venue: m.Exchange, Currencies: m.Currencies, TradingSupported: venue.TradingSupported(m.Exchange)})
			}
			return nil, out, nil
		})

	addTool(s, env, &sdk.Tool{Name: "market_list_expiries", Annotations: ro,
		InputSchema: schemaFor[expiriesIn](venueField),
		Description: "List an underlying's option expiry dates on a venue, nearest first, with days to expiry, forward price and number of strikes. " + marketNote},
		func(ctx context.Context, _ *sdk.CallToolRequest, in expiriesIn) (*sdk.CallToolResult, expiriesOut, error) {
			ex, err := src.Expiries(ctx, in.Venue, in.Currency)
			if err != nil {
				return nil, expiriesOut{}, siteErr(err)
			}
			out := expiriesOut{Venue: in.Venue, Currency: in.Currency, IndexUSD: ex.IndexUSD, Expiries: []expiryOut{}, Note: marketNote}
			for _, e := range ex.Expiries {
				out.Expiries = append(out.Expiries, expiryOut{
					Date: e.Date, DaysToExpiry: math.Round(e.DaysToExpiry*10) / 10, ForwardUSD: e.ForwardUSD, Strikes: e.Strikes,
				})
			}
			return nil, out, nil
		})

	addTool(s, env, &sdk.Tool{Name: "market_get_chain", Annotations: ro,
		InputSchema: schemaFor[chainIn](edits{"venue": oneOf(secrets.Venues...), "strikes_around": func(s *jsonschema.Schema) {
			lo, hi := 1.0, 60.0
			s.Minimum, s.Maximum = &lo, &hi
		}}),
		Description: "One expiry's option chain around the money: per strike, the call and put instrument names with bid/ask/mid in the unit an order takes (and USD), sizes and implied volatility. " + marketNote},
		func(ctx context.Context, _ *sdk.CallToolRequest, in chainIn) (*sdk.CallToolResult, chainOut, error) {
			c, err := src.Chain(ctx, in.Venue, in.Currency, in.Expiry)
			if err != nil {
				return nil, chainOut{}, siteErr(err)
			}
			around := in.StrikesAround
			if around <= 0 {
				around = 6
			}
			rows := nearForward(c.Rows, c.ForwardUSD, around)
			now := time.Now()
			out := chainOut{
				Venue: in.Venue, Currency: in.Currency, Date: c.Date, ForwardUSD: c.ForwardUSD, IndexUSD: c.IndexUSD,
				Rows: []chainRowOut{}, OmittedRows: len(c.Rows) - len(rows), Note: marketNote,
				URL: l.page(defLang, "/dashboard", url.Values{"exchange": {in.Venue}, "currency": {in.Currency}, "expiry": {unix(c.Expiry)}}),
			}
			for _, r := range rows {
				row := chainRowOut{Strike: r.Strike}
				if r.Call != nil {
					q := toMarketQuote(in.Venue, *r.Call, now)
					row.Call = &q
				}
				if r.Put != nil {
					q := toMarketQuote(in.Venue, *r.Put, now)
					row.Put = &q
				}
				out.Rows = append(out.Rows, row)
			}
			return nil, out, nil
		})

	addTool(s, env, &sdk.Tool{Name: "market_get_quote", Annotations: ro,
		InputSchema: schemaFor[quoteIn](venueField),
		Description: "One option's live book: bid/ask/mid/mark in the unit an order takes (and USD), sizes, implied volatility and age. " + marketNote},
		func(ctx context.Context, _ *sdk.CallToolRequest, in quoteIn) (*sdk.CallToolResult, quoteOut, error) {
			q, err := src.Quote(ctx, in.Venue, in.Instrument)
			if err != nil {
				return nil, quoteOut{}, siteErr(err)
			}
			return nil, quoteOut{marketQuote: toMarketQuote(in.Venue, q, time.Now()), Venue: in.Venue, UnderlyingUSD: q.Underlying, Note: marketNote}, nil
		})
}

// nearForward keeps the n strikes on each side of forward, in strike
// order. With no forward known it keeps the middle of the ladder.
func nearForward(rows []api.ChainRow, forward float64, n int) []api.ChainRow {
	if len(rows) <= 2*n {
		return rows
	}
	at := len(rows) / 2
	if forward > 0 {
		at, _ = slices.BinarySearchFunc(rows, forward, func(r api.ChainRow, f float64) int { return cmp.Compare(r.Strike, f) })
	}
	lo, hi := max(at-n, 0), min(at+n, len(rows))
	if hi-lo < 2*n { // clamped at an end: fill from the other side
		if lo == 0 {
			hi = min(2*n, len(rows))
		} else {
			lo = max(len(rows)-2*n, 0)
		}
	}
	return rows[lo:hi]
}
