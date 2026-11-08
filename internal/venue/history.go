package venue

import (
	"context"
	"sort"
	"time"

	"github.com/OptionsBoss/bossmcp/internal/secrets"
)

// The history side of a venue: what the account already did, read-only.
// It sits beside Client, not inside it, because every venue has it (even
// those with no order adapter) and none of it can change anything.
//
// Conventions every adapter follows, so the AI can compare venues:
//   - lists come newest first;
//   - Fee is what the account PAID: positive is a charge, negative a
//     rebate (OKX reports the opposite sign; its adapter flips it);
//   - amounts are in the venue's own units and currencies, named beside
//     each number -- nothing is converted to USD here;
//   - a field a venue doesn't report is left out, never invented.

// MaxHistoryRange is the widest window one call may ask for. It bounds
// the number of requests an adapter makes (Bybit allows 7 days per
// request) and is within what OKX keeps for fills.
const MaxHistoryRange = 90 * 24 * time.Hour

// HistoryQuery is a window of history. Start and End are both set (the
// tool fills the defaults); Limit bounds the rows returned.
type HistoryQuery struct {
	Start, End time.Time
	// Instrument limits the rows to one instrument; "" means all options.
	Instrument string
	Limit      int
}

// Trade is one fill.
type Trade struct {
	ID          string    `json:"trade_id"`
	OrderID     string    `json:"order_id,omitempty"`
	Instrument  string    `json:"instrument"`
	Side        string    `json:"side"`
	Price       float64   `json:"price"`
	Amount      float64   `json:"amount"`
	Fee         float64   `json:"fee"`
	FeeCurrency string    `json:"fee_currency,omitempty"`
	Liquidity   string    `json:"liquidity,omitempty"`
	IndexPrice  float64   `json:"index_price,omitempty"`
	Label       string    `json:"label,omitempty"`
	RealizedPL  *float64  `json:"realized_pl,omitempty"`
	PLCurrency  string    `json:"pl_currency,omitempty"`
	Time        time.Time `json:"time"`
}

// Settlement is an option's expiry or exercise, as it hit the account.
type Settlement struct {
	ID              string    `json:"id,omitempty"`
	Instrument      string    `json:"instrument"`
	Type            string    `json:"type"`
	Detail          string    `json:"detail,omitempty"`
	Position        float64   `json:"position,omitempty"`
	SettlementPrice float64   `json:"settlement_price,omitempty"`
	RealizedPL      float64   `json:"realized_pl"`
	Fee             float64   `json:"fee,omitempty"`
	Currency        string    `json:"currency,omitempty"`
	Time            time.Time `json:"time"`
}

// TradePage is what Trades returns. Truncated means the window held more
// than Limit rows; the rest lie before the oldest one returned.
type TradePage struct {
	Trades    []Trade
	Truncated bool
}

// SettlementPage is Settlements' counterpart.
type SettlementPage struct {
	Settlements []Settlement
	Truncated   bool
}

// History is one authenticated account's past, read-only.
type History interface {
	Trades(ctx context.Context, q HistoryQuery) (TradePage, error)
	Settlements(ctx context.Context, q HistoryQuery) (SettlementPage, error)
}

// NewHistory builds the history reader for an account on any of the
// three venues. Like NewClient, the credential is the caller's to fetch
// at the moment of need and drop.
func NewHistory(venueName string, network secrets.Network, cred secrets.Credential) (History, error) {
	switch venueName {
	case "deribit":
		return newDeribit(deribitBase[network], cred), nil
	case "okx":
		return newOKX(okxBase, network == secrets.Testnet, cred), nil
	case "bybit":
		return newBybit(bybitBase[network], cred), nil
	}
	return nil, ErrUnsupported
}

// finishTrades sorts, drops repeats of one trade ID (adapters
// re-read the boundary millisecond on purpose, to never lose a fill) and
// applies the limit, reporting whether anything was cut.
func finishTrades(ts []Trade, limit int) ([]Trade, bool) {
	seen := make(map[string]bool, len(ts))
	out := ts[:0:0]
	for _, t := range ts {
		if t.ID != "" {
			if seen[t.ID] {
				continue
			}
			seen[t.ID] = true
		}
		out = append(out, t)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Time.After(out[j].Time) })
	if limit > 0 && len(out) > limit {
		return out[:limit], true
	}
	return out, false
}

func finishSettlements(ss []Settlement, limit int) ([]Settlement, bool) {
	seen := make(map[string]bool, len(ss))
	out := ss[:0:0]
	for _, s := range ss {
		if s.ID != "" {
			k := s.ID + "|" + s.Currency
			if seen[k] {
				continue
			}
			seen[k] = true
		}
		out = append(out, s)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Time.After(out[j].Time) })
	if limit > 0 && len(out) > limit {
		return out[:limit], true
	}
	return out, false
}

func pf(f float64) *float64 { return &f }
