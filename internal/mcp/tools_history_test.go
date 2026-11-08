package mcp

import (
	"context"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/OptionsBoss/bossmcp/internal/secrets"
	"github.com/OptionsBoss/bossmcp/internal/venue"
)

type fakeHistory struct {
	queries []venue.HistoryQuery
	trades  venue.TradePage
	settles venue.SettlementPage
	err     error
}

func (f *fakeHistory) Trades(_ context.Context, q venue.HistoryQuery) (venue.TradePage, error) {
	f.queries = append(f.queries, q)
	return f.trades, f.err
}
func (f *fakeHistory) Settlements(_ context.Context, q venue.HistoryQuery) (venue.SettlementPage, error) {
	f.queries = append(f.queries, q)
	return f.settles, f.err
}

func historyFixture(t *testing.T) (*tradingFixture, *fakeHistory) {
	t.Helper()
	f := newTradingFixture(t, deny)
	h := &fakeHistory{}
	f.trading.NewHistory = func(v string, n secrets.Network, c secrets.Credential) (venue.History, error) {
		if c.APIKey != keySentinel {
			t.Errorf("history built without the keychain credential")
		}
		return h, nil
	}
	return f, h
}

func TestGetTradesSummarizesAndNeverAsks(t *testing.T) {
	f, h := historyFixture(t)
	at := time.Date(2026, 10, 20, 12, 0, 0, 0, time.UTC)
	h.trades = venue.TradePage{Trades: []venue.Trade{
		{ID: "1", Instrument: inst, Side: "sell", Fee: 0.0001, FeeCurrency: "BTC", RealizedPL: pf(0.002), PLCurrency: "BTC", Time: at},
		{ID: "2", Instrument: inst, Side: "buy", Fee: -0.00002, FeeCurrency: "BTC", Time: at.Add(-time.Hour)},
	}, Truncated: true}
	var out tradesOut
	call(t, f.cs, "venue_get_trades", map[string]any{"venue": "deribit", "limit": 2, "start": "2026-10-01", "end": "2026-10-20T12:00:00Z"}, &out)

	if len(f.notifier.asked) != 0 {
		t.Fatal("a read asked for consent")
	}
	if out.Account.AccountName != "main" || out.Summary.Count != 2 || !out.Truncated {
		t.Fatalf("out = %+v", out)
	}
	if got := out.Summary.FeesPaid["BTC"]; got < 0.00007 || got > 0.00009 {
		t.Fatalf("fees = %v", out.Summary.FeesPaid)
	}
	if out.Summary.RealizedPL["BTC"] != 0.002 || out.Summary.RowsWithPL != 1 {
		t.Fatalf("pl = %+v", out.Summary)
	}
	if out.NextEnd != at.Add(-time.Hour).Format(time.RFC3339Nano) {
		t.Fatalf("next_end = %q, want the oldest returned trade", out.NextEnd)
	}
	q := h.queries[0]
	if q.Limit != 2 || q.Start.Format("2006-01-02") != "2026-10-01" || !q.End.Equal(at) {
		t.Fatalf("query = %+v", q)
	}
}

func TestGetTradesDefaultsAndMainnetReads(t *testing.T) {
	f, h := historyFixture(t)
	f.accounts.SetDefault("deribit", "hedge") // mainnet, orders disabled: reads still work
	var out tradesOut
	call(t, f.cs, "venue_get_trades", map[string]any{"venue": "deribit"}, &out)
	q := h.queries[0]
	if out.Account.Network != "mainnet" || q.Limit != 100 || q.End.Sub(q.Start) != 7*24*time.Hour {
		t.Fatalf("out = %+v, query = %+v", out.Account, q)
	}
	if out.Trades == nil {
		t.Fatal("no trades must be [] not null")
	}
}

func TestGetSettlements(t *testing.T) {
	f, h := historyFixture(t)
	h.settles = venue.SettlementPage{Settlements: []venue.Settlement{
		{Instrument: inst, Type: "delivery", RealizedPL: 0.01, Currency: "BTC", Time: time.Now()},
		{Instrument: inst, Type: "delivery", RealizedPL: -0.004, Currency: "BTC", Time: time.Now()},
	}}
	var out settlementsOut
	call(t, f.cs, "venue_get_settlements", map[string]any{"venue": "bybit"}, &out)
	if out.Account.Venue != "bybit" || out.Summary.Count != 2 || out.Summary.RealizedPL["BTC"] < 0.0059 || out.Summary.RealizedPL["BTC"] > 0.0061 {
		t.Fatalf("out = %+v", out)
	}
}

func TestHistoryArgumentErrors(t *testing.T) {
	f, h := historyFixture(t)
	for name, args := range map[string]map[string]any{
		"bad start":       {"venue": "deribit", "start": "yesterday"},
		"start after end": {"venue": "deribit", "start": "2026-10-10", "end": "2026-10-01"},
		"over 90 days":    {"venue": "deribit", "start": "2026-01-01", "end": "2026-10-01"},
	} {
		if code := callErr(t, f.cs, "venue_get_trades", args); code != CodeInvalidArgument {
			t.Errorf("%s: code %q", name, code)
		}
	}
	for name, args := range map[string]map[string]any{
		"limit 0 over":   {"venue": "deribit", "limit": 501},
		"limit negative": {"venue": "deribit", "limit": -1},
		"venue":          {"venue": "ftx"},
	} {
		callInvalid(t, f.cs, "venue_get_trades", args)
		_ = name
	}
	if code := callErr(t, f.cs, "venue_get_trades", map[string]any{"venue": "okx"}); code != CodeNoAccount {
		t.Errorf("okx without an account: %q", code)
	}
	if len(h.queries) != 0 || f.builds != 0 {
		t.Fatal("an invalid call reached the venue")
	}
}

func TestHistoryVenueError(t *testing.T) {
	f, h := historyFixture(t)
	h.err = &venue.Error{Venue: "deribit", Code: "13004", Message: "invalid_credentials"}
	if code := callErr(t, f.cs, "venue_get_settlements", map[string]any{"venue": "deribit"}); code != CodeVenueError {
		t.Fatalf("code = %q", code)
	}
}

func TestHistoryNeverLeaksSecrets(t *testing.T) {
	f, _ := historyFixture(t)
	res, err := f.cs.CallTool(context.Background(), &sdk.CallToolParams{Name: "venue_get_trades", Arguments: map[string]any{"venue": "deribit"}})
	if err != nil {
		t.Fatal(err)
	}
	if s := toolText(res); strings.Contains(s, "sentinel") {
		t.Fatalf("result leaks a credential: %s", s)
	}
}

func pf(f float64) *float64 { return &f }
