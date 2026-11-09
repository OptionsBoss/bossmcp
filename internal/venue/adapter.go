// Package venue is BOSSMCP's authenticated side of the exchanges: placing,
// cancelling and amending orders, and reading the account's positions,
// balances and open orders. It is the only code in the repository that
// signs a request to a venue, and it only ever does so with a credential
// read from the OS keychain (internal/secrets).
//
// Market data never comes from here: the order preview reads the same
// Pool cmd/boss does, fed by cmd/ingest through Redis (PROMPT.md §2.9).
// The root internal/exchange packages are unauthenticated market-data
// adapters; this package doesn't extend them, it sits beside them.
package venue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/OptionsBoss/bossmcp/internal/secrets"
)

// ErrUnsupported is returned for a venue whose trading adapter doesn't
// exist yet (OKX and Bybit come after Deribit, PROMPT.md §0).
var ErrUnsupported = errors.New("trading on this venue is not supported yet")

// Side of an order.
type Side string

const (
	Buy  Side = "buy"
	Sell Side = "sell"
)

// TimeInForce values, in Deribit's spelling, which the other adapters will
// map from.
var TimesInForce = []string{"good_til_cancelled", "good_til_day", "fill_or_kill", "immediate_or_cancel"}

// OrderRequest is a limit order (PROMPT.md §0: limit only). Amount and
// Price are in the venue's own units for the instrument: on Deribit's
// inverse options, Amount is in the underlying coin (0.1 = 0.1 BTC) and
// Price is in the coin per 1 coin of underlying (0.0125 BTC).
type OrderRequest struct {
	Instrument  string
	Side        Side
	Amount      float64
	Price       float64
	PostOnly    bool
	TimeInForce string
	Label       string
}

// AmendRequest changes an open order's amount and/or price.
type AmendRequest struct {
	OrderID  string
	Amount   float64
	Price    float64
	PostOnly bool
}

// Order is an order as the venue reports it.
type Order struct {
	ID          string    `json:"order_id"`
	Instrument  string    `json:"instrument"`
	Side        string    `json:"side"`
	State       string    `json:"state"`
	Type        string    `json:"type"`
	Price       float64   `json:"price"`
	Amount      float64   `json:"amount"`
	Filled      float64   `json:"filled_amount"`
	AvgPrice    float64   `json:"average_price,omitempty"`
	PostOnly    bool      `json:"post_only"`
	TimeInForce string    `json:"time_in_force,omitempty"`
	Label       string    `json:"label,omitempty"`
	Created     time.Time `json:"created"`
}

// Position is one open position.
type Position struct {
	Instrument    string  `json:"instrument"`
	Kind          string  `json:"kind"`
	Direction     string  `json:"direction"`
	Size          float64 `json:"size"`
	AvgPrice      float64 `json:"average_price"`
	AvgPriceUSD   float64 `json:"average_price_usd,omitempty"`
	MarkPrice     float64 `json:"mark_price"`
	IndexPrice    float64 `json:"index_price"`
	FloatingPL    float64 `json:"floating_pl"`
	FloatingPLUSD float64 `json:"floating_pl_usd,omitempty"`
	Delta         float64 `json:"delta"`
}

// Balance is one currency's account summary.
type Balance struct {
	Currency          string  `json:"currency"`
	Equity            float64 `json:"equity"`
	Balance           float64 `json:"balance"`
	AvailableFunds    float64 `json:"available_funds"`
	MarginBalance     float64 `json:"margin_balance"`
	InitialMargin     float64 `json:"initial_margin"`
	MaintenanceMargin float64 `json:"maintenance_margin"`
}

// Client is one authenticated account on one venue.
type Client interface {
	PlaceOrder(ctx context.Context, r OrderRequest) (Order, error)
	CancelOrder(ctx context.Context, id string) (Order, error)
	AmendOrder(ctx context.Context, r AmendRequest) (Order, error)
	GetOrder(ctx context.Context, id string) (Order, error)
	OpenOrders(ctx context.Context) ([]Order, error)
	Positions(ctx context.Context) ([]Position, error)
	Balances(ctx context.Context) ([]Balance, error)
	// PriceUnit names the unit Price is quoted in for instrument -- what
	// the consent prompt prints next to every price.
	PriceUnit(instrument string) string
}

// NewClient builds the client for an account. The credential is the
// caller's to fetch from the keychain at the moment it's needed and drop
// afterwards; Client keeps it only for its own lifetime.
func NewClient(venueName string, network secrets.Network, cred secrets.Credential) (Client, error) {
	if !TradingSupported(venueName) {
		return nil, ErrUnsupported
	}
	return newDeribit(deribitBase[network], cred), nil
}

// TradingSupported reports whether venueName has an authenticated adapter.
func TradingSupported(venueName string) bool { return venueName == "deribit" }

// Error is a venue's own rejection of a request (bad tick size, not
// enough funds, unknown order...), passed through to the AI with the
// venue's code and message so it can correct itself.
type Error struct {
	Venue   string
	Code    string
	Message string
}

func (e *Error) Error() string { return fmt.Sprintf("%s error %s: %s", e.Venue, e.Code, e.Message) }

// num decodes a JSON number that a venue sometimes sends as a string
// (OKX/Bybit do it everywhere; Deribit sends "market_price" for a market
// order's price), turning anything non-numeric into 0.
type num float64

func (n *num) UnmarshalJSON(b []byte) error {
	var f float64
	if err := json.Unmarshal(b, &f); err == nil {
		*n = num(f)
		return nil
	}
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	f, _ = strconv.ParseFloat(s, 64)
	*n = num(f)
	return nil
}

// PriceUnit is the unit an instrument's order price is quoted in on a
// venue, or "" where BOSSMCP doesn't know it yet (venues without a
// trading adapter) -- callers then show USD only rather than guess.
// Deribit's inverse options ("BTC-27JUN25-100000-C") are priced in their
// coin, its inverse futures and perpetuals ("BTC-PERPETUAL",
// "BTC-27JUN25") in USD, and everything linear ("BTC_USDC-...") in its
// quote currency.
func PriceUnit(venueName, instrument string) string {
	if venueName != "deribit" {
		return ""
	}
	coin, _, _ := strings.Cut(instrument, "-")
	if _, quote, linear := strings.Cut(coin, "_"); linear {
		return quote
	}
	if IsOption(instrument) {
		return coin
	}
	return "USD"
}

// IsOption reports whether instrument names an option: the venues
// BOSSMCP knows all end an option's name in a strike and C or P
// ("BTC-27JUN25-100000-C" on Deribit, "BTC-USD-250627-100000-C" on OKX).
// BOSSMCP only trades options: a future's or a perpetual's size and price
// are in other units, which neither the tools nor the preview speak.
func IsOption(instrument string) bool {
	parts := strings.Split(instrument, "-")
	last := parts[len(parts)-1]
	return len(parts) >= 4 && (last == "C" || last == "P")
}

// UncertainError is a state-changing request whose outcome nobody knows:
// it was (or may have been) sent, but no readable answer came back -- the
// connection dropped, the call timed out, a proxy answered with an error
// page. The venue may have acted on it; retrying blindly could place an
// order twice.
type UncertainError struct {
	Venue  string
	Method string
	Err    error
}

func (e *UncertainError) Error() string {
	return fmt.Sprintf("%s %s: no answer from the venue, so the request may or may not have been carried out: %v", e.Venue, e.Method, e.Err)
}

func (e *UncertainError) Unwrap() error { return e.Err }
