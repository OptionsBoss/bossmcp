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
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/OptionsBoss/bossmcp/internal/secrets"
)

// ErrUnsupported is returned for a venue BOSSMCP has no adapter for.
var ErrUnsupported = errors.New("trading on this venue is not supported yet")

// Side of an order.
type Side string

const (
	Buy  Side = "buy"
	Sell Side = "sell"
)

// TimeInForce values, in Deribit's spelling, which the other adapters map
// from (CheckOrder says which each one takes).
var TimesInForce = []string{"good_til_cancelled", "good_til_day", "fill_or_kill", "immediate_or_cancel"}

// OrderRequest is a limit order (PROMPT.md §0: limit only). Amount is in
// the underlying coin on every venue (0.1 = 0.1 BTC; the OKX adapter
// converts to and from its contracts), Price in the venue's price unit
// (PriceUnit): coin per 1 coin of underlying on Deribit's and OKX's
// inverse options (0.0125 BTC), USDC or USDT on Bybit's.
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

// Prechecker is a Client that can tell, before the user is asked, that
// the venue would refuse an order as it stands (OKX: a size that isn't a
// whole number of contracts). It may ask the venue (public data only) but
// never changes anything. A *Error from it is the order's fault; any
// other error is the venue's.
type Prechecker interface {
	Precheck(ctx context.Context, r OrderRequest) error
}

// NewClient builds the client for an account. The credential is the
// caller's to fetch from the keychain at the moment it's needed and drop
// afterwards; Client keeps it only for its own lifetime.
func NewClient(venueName string, network secrets.Network, cred secrets.Credential) (Client, error) {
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

// TradingSupported reports whether venueName has an authenticated adapter.
func TradingSupported(venueName string) bool {
	return venueName == "deribit" || venueName == "okx" || venueName == "bybit"
}

// CheckOrder is what a venue would refuse in an order before it's sent,
// knowable without asking it: checked before the user is asked anything.
// Deribit takes every time in force; OKX and Bybit have no good-til-day,
// and their post-only is a time in force of its own, so it can't be
// combined with fill-or-kill or immediate-or-cancel.
func CheckOrder(venueName string, r OrderRequest) error {
	if venueName == "deribit" {
		return nil
	}
	switch r.TimeInForce {
	case "good_til_day":
		return fmt.Errorf("%s has no good_til_day; use good_til_cancelled, fill_or_kill or immediate_or_cancel", venueName)
	case "fill_or_kill", "immediate_or_cancel":
		if r.PostOnly {
			return fmt.Errorf("on %s an order can't be both post_only and %s", venueName, r.TimeInForce)
		}
	}
	return nil
}

// AmendsPostOnly reports whether amending an order can turn its post-only
// on or off: Deribit's edit can, OKX's and Bybit's amend can't (cancel
// and place it again instead).
func AmendsPostOnly(venueName string) bool { return venueName == "deribit" }

// OrderLabel is the label BOSSMCP gives an order, tying it on the venue's
// side to the consent that approved it (its audit.log entry): leg 0 for a
// single order, 1.. for a batch's. Letters and digits only, at most 32
// characters, so every venue takes it as it is (OKX's clOrdId allows
// nothing else).
func OrderLabel(consentID string, leg int) string {
	if leg == 0 {
		return "bossmcp" + consentID
	}
	return "bossmcp" + consentID + "n" + strconv.Itoa(leg)
}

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
// venue, or "" where BOSSMCP doesn't know it -- callers then show USD
// only rather than guess. OKX's options are coin-margined and priced in
// the coin, like Deribit's inverse ones; Bybit's in their settlement
// stablecoin (USDC, or the one the symbol ends in).
// Deribit's inverse options ("BTC-27JUN25-100000-C") are priced in their
// coin, its inverse futures and perpetuals ("BTC-PERPETUAL",
// "BTC-27JUN25") in USD, and everything linear ("BTC_USDC-...") in its
// quote currency.
func PriceUnit(venueName, instrument string) string {
	switch venueName {
	case "okx":
		// "BTC-USD-250627-100000-C": coin-margined, priced in the coin.
		p := strings.Split(instrument, "-")
		if len(p) < 2 || !IsOption(instrument) {
			return ""
		}
		if p[1] == "USD" {
			return p[0]
		}
		return p[1]
	case "bybit":
		if !IsOption(instrument) {
			return ""
		}
		return bybitQuote(instrument)
	case "deribit":
	default:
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
	// Bybit names an option's settlement coin last when it isn't USDC.
	for _, settle := range []string{"-USDT", "-USDC"} {
		instrument = strings.TrimSuffix(instrument, settle)
	}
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

// ambiguous are the error codes with which a venue answers without knowing
// what became of the request. OKX says so of 50004 and 51149 ("does not
// mean that the request was successful or failed"); the others are each
// venue's "system error" or "server timeout", which promise nothing
// either. Reading one as a rejection would tell the AI nothing changed,
// and it would place the order again.
var ambiguous = map[string][]string{
	"okx":     {"50004", "50026", "51149"},
	"bybit":   {"10000", "10016"},
	"deribit": {"11094"},
}

// answerError is the error for a venue's own error answer.
func answerError(venueName, method, code, message string) error {
	e := &Error{Venue: venueName, Code: code, Message: message}
	if slices.Contains(ambiguous[venueName], code) {
		return &UncertainError{Venue: venueName, Method: method, Err: e}
	}
	return e
}

func (e *UncertainError) Error() string {
	return fmt.Sprintf("%s %s: no clear answer from the venue, so the request may or may not have been carried out: %v", e.Venue, e.Method, e.Err)
}

func (e *UncertainError) Unwrap() error { return e.Err }
