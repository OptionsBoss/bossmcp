package mcp

import (
	"context"
	"errors"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/OptionsBoss/bossmcp/internal/secrets"
	"github.com/OptionsBoss/bossmcp/internal/venue"
)

// History tools: what the venue's default account already did, for P&L
// and post-mortems. Read-only like venue_get_positions: no consent, the
// credential comes from the keychain only after the arguments check out,
// and it never appears in a result.

const (
	defaultHistoryWindow = 7 * 24 * time.Hour
	defaultHistoryLimit  = 100
	maxHistoryLimit      = 500
)

type historyIn struct {
	Venue      string `json:"venue" jsonschema:"deribit, okx or bybit"`
	Start      string `json:"start,omitempty" jsonschema:"window start, RFC 3339 (2026-10-01T00:00:00Z) or a date (2026-10-01, UTC); default 7 days before end"`
	End        string `json:"end,omitempty" jsonschema:"window end, same formats; default now. The window is at most 90 days"`
	Instrument string `json:"instrument,omitempty" jsonschema:"only this venue instrument, e.g. BTC-27JUN25-100000-C; default all options"`
	Limit      int    `json:"limit,omitempty" jsonschema:"most rows to return, newest first; default 100"`
}

type historyWindow struct {
	Start string `json:"start"`
	End   string `json:"end"`
}

type tradesSummary struct {
	Count int `json:"count"`
	// Fees paid per currency (negative: rebates exceeded fees).
	FeesPaid map[string]float64 `json:"fees_paid"`
	// RealizedPL per currency, summed over the rows where the venue
	// reports one; RowsWithPL says how many that was.
	RealizedPL map[string]float64 `json:"realized_pl,omitempty"`
	RowsWithPL int                `json:"rows_with_pl,omitempty"`
}

type tradesOut struct {
	Account   accountOut    `json:"account"`
	Window    historyWindow `json:"window"`
	Trades    []venue.Trade `json:"trades"`
	Summary   tradesSummary `json:"summary" jsonschema:"totals over the returned trades only"`
	Truncated bool          `json:"truncated" jsonschema:"true when the window held more trades than limit; the rest are older than the last one returned"`
	NextEnd   string        `json:"next_end,omitempty" jsonschema:"when truncated, pass this as end to continue; the boundary trade can come again, so drop repeats by trade_id"`
	Note      string        `json:"note"`
}

type settlementsSummary struct {
	Count      int                `json:"count"`
	RealizedPL map[string]float64 `json:"realized_pl"`
}

type settlementsOut struct {
	Account     accountOut         `json:"account"`
	Window      historyWindow      `json:"window"`
	Settlements []venue.Settlement `json:"settlements"`
	Summary     settlementsSummary `json:"summary" jsonschema:"totals over the returned rows only"`
	Truncated   bool               `json:"truncated"`
	NextEnd     string             `json:"next_end,omitempty" jsonschema:"when truncated, pass this as end to continue"`
	Note        string             `json:"note"`
}

const historyNote = "Amounts are in each venue's own currency, as named beside them; nothing is converted to USD. fee is what the account paid (negative is a rebate)."

// history resolves the call's account and reader, and the checked window.
func (t *Trading) history(accounts *secrets.Store, in historyIn) (accountOut, venue.History, venue.HistoryQuery, error) {
	q, err := historyQuery(in, time.Now())
	if err != nil {
		return accountOut{}, nil, q, err
	}
	acc, cred, err := t.resolve(accounts, in.Venue, false)
	if err != nil {
		return accountOut{}, nil, q, err
	}
	build := t.NewHistory
	if build == nil {
		build = venue.NewHistory
	}
	h, err := build(acc.Venue, acc.Network, cred)
	if errors.Is(err, venue.ErrUnsupported) {
		return accountOut{}, nil, q, &Error{Code: CodeVenueUnsupported, Message: venueNames[in.Venue] + " history is not supported"}
	}
	if err != nil {
		return accountOut{}, nil, q, err
	}
	return accountOut{Venue: acc.Venue, AccountName: acc.Name, Network: string(acc.Network)}, h, q, nil
}

func parseWhen(field, s string) (time.Time, error) {
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC(), nil
		}
	}
	return time.Time{}, invalidArgument("%s must be an RFC 3339 time (2026-10-01T00:00:00Z) or a date (2026-10-01)", field)
}

func historyQuery(in historyIn, now time.Time) (venue.HistoryQuery, error) {
	q := venue.HistoryQuery{End: now.UTC().Truncate(time.Millisecond), Instrument: in.Instrument, Limit: in.Limit}
	var err error
	if in.End != "" {
		if q.End, err = parseWhen("end", in.End); err != nil {
			return q, err
		}
	}
	if in.Start != "" {
		if q.Start, err = parseWhen("start", in.Start); err != nil {
			return q, err
		}
	} else {
		q.Start = q.End.Add(-defaultHistoryWindow)
	}
	switch {
	case !q.Start.Before(q.End):
		return q, invalidArgument("start must be before end")
	case q.End.Sub(q.Start) > venue.MaxHistoryRange:
		return q, invalidArgument("the window is at most 90 days; ask for it in pieces")
	case q.Limit < 0 || q.Limit > maxHistoryLimit:
		return q, invalidArgument("limit must be between 1 and %d", maxHistoryLimit)
	}
	if q.Limit == 0 {
		q.Limit = defaultHistoryLimit
	}
	return q, nil
}

func windowOut(q venue.HistoryQuery) historyWindow {
	return historyWindow{Start: q.Start.Format(time.RFC3339), End: q.End.Format(time.RFC3339)}
}

func summarizeTrades(ts []venue.Trade) tradesSummary {
	s := tradesSummary{Count: len(ts), FeesPaid: map[string]float64{}}
	for _, t := range ts {
		s.FeesPaid[t.FeeCurrency] += t.Fee
		if t.RealizedPL != nil {
			if s.RealizedPL == nil {
				s.RealizedPL = map[string]float64{}
			}
			s.RealizedPL[t.PLCurrency] += *t.RealizedPL
			s.RowsWithPL++
		}
	}
	return s
}

func summarizeSettlements(ss []venue.Settlement) settlementsSummary {
	s := settlementsSummary{Count: len(ss), RealizedPL: map[string]float64{}}
	for _, x := range ss {
		s.RealizedPL[x.Currency] += x.RealizedPL
	}
	return s
}

func historySchema() *jsonschema.Schema {
	return schemaFor[historyIn](edits{
		"venue": venueEnum,
		"limit": func(s *jsonschema.Schema) {
			lo, hi := 1.0, float64(maxHistoryLimit)
			s.Minimum, s.Maximum = &lo, &hi
		},
	})
}

func addHistoryTools(s *sdk.Server, accounts *secrets.Store, t *Trading, env *toolEnv) {
	ro := &sdk.ToolAnnotations{ReadOnlyHint: true}
	addTool(s, env, &sdk.Tool{Name: "venue_get_trades", Annotations: ro,
		InputSchema: historySchema(),
		Description: "Fills (executed trades) of the venue's default account in a time window, newest first: instrument, side, price, amount, fee, maker/taker, the order and label that produced it, and the venue's realized P&L per fill where it reports one (Deribit, OKX). Works on Deribit, OKX and Bybit. Use it with venue_get_settlements to analyze realized P&L, fees and execution quality. The summary totals only the rows returned; when truncated, ask again with end=next_end."},
		func(ctx context.Context, _ *sdk.CallToolRequest, in historyIn) (*sdk.CallToolResult, tradesOut, error) {
			acc, h, q, err := t.history(accounts, in)
			if err != nil {
				return nil, tradesOut{}, err
			}
			page, err := h.Trades(ctx, q)
			if err != nil {
				return nil, tradesOut{}, venueErr(err)
			}
			out := tradesOut{Account: acc, Window: windowOut(q), Trades: nonNil(page.Trades),
				Summary: summarizeTrades(page.Trades), Truncated: page.Truncated, Note: historyNote}
			if page.Truncated && len(page.Trades) > 0 {
				out.NextEnd = page.Trades[len(page.Trades)-1].Time.Format(time.RFC3339Nano)
			}
			return nil, out, nil
		})

	addTool(s, env, &sdk.Tool{Name: "venue_get_settlements", Annotations: ro,
		InputSchema: historySchema(),
		Description: "Option expiries and exercises of the venue's default account in a time window, newest first: instrument, position, settlement price, realized P&L and fee, with its currency. Expiry P&L is not in venue_get_trades, so add the two for the full realized P&L. Works on Deribit, OKX and Bybit. When truncated, ask again with end=next_end."},
		func(ctx context.Context, _ *sdk.CallToolRequest, in historyIn) (*sdk.CallToolResult, settlementsOut, error) {
			acc, h, q, err := t.history(accounts, in)
			if err != nil {
				return nil, settlementsOut{}, err
			}
			page, err := h.Settlements(ctx, q)
			if err != nil {
				return nil, settlementsOut{}, venueErr(err)
			}
			out := settlementsOut{Account: acc, Window: windowOut(q), Settlements: nonNil(page.Settlements),
				Summary: summarizeSettlements(page.Settlements), Truncated: page.Truncated, Note: historyNote}
			if page.Truncated && len(page.Settlements) > 0 {
				out.NextEnd = page.Settlements[len(page.Settlements)-1].Time.Format(time.RFC3339Nano)
			}
			return nil, out, nil
		})
}
