package venue

import (
	"context"
	"time"
)

// Deribit history (docs.deribit.com): fills come from
// private/get_user_trades_by_{instrument,currency}_and_time, newest first
// ("sorting":"desc"), with has_more; expiries from
// private/get_settlement_history_by_currency, paged by continuation.
// There is no "any" currency for these, so a window without an
// instrument is read per settlement currency.
var deribitCurrencies = []string{"BTC", "ETH", "USDC", "USDT"}

const deribitPage = 1000

type deribitTrade struct {
	TradeID     string `json:"trade_id"`
	OrderID     string `json:"order_id"`
	Instrument  string `json:"instrument_name"`
	Direction   string `json:"direction"`
	Price       num    `json:"price"`
	Amount      num    `json:"amount"`
	Fee         num    `json:"fee"`
	FeeCurrency string `json:"fee_currency"`
	Liquidity   string `json:"liquidity"`
	IndexPrice  num    `json:"index_price"`
	Label       string `json:"label"`
	ProfitLoss  *num   `json:"profit_loss"`
	Timestamp   int64  `json:"timestamp"`
}

func (t deribitTrade) trade() Trade {
	out := Trade{
		ID: t.TradeID, OrderID: t.OrderID, Instrument: t.Instrument, Side: t.Direction,
		Price: float64(t.Price), Amount: float64(t.Amount), Fee: float64(t.Fee), FeeCurrency: t.FeeCurrency,
		IndexPrice: float64(t.IndexPrice), Label: t.Label, Time: time.UnixMilli(t.Timestamp).UTC(),
	}
	switch t.Liquidity {
	case "M":
		out.Liquidity = "maker"
	case "T":
		out.Liquidity = "taker"
	default:
		out.Liquidity = t.Liquidity // "MT": maker and taker in one fill
	}
	if t.ProfitLoss != nil {
		out.RealizedPL, out.PLCurrency = pf(float64(*t.ProfitLoss)), t.FeeCurrency
	}
	return out
}

func (d *deribit) Trades(ctx context.Context, q HistoryQuery) (TradePage, error) {
	var all []Trade
	truncated := false
	read := func(method string, base map[string]any) error {
		end := q.End
		for {
			params := map[string]any{
				"start_timestamp": q.Start.UnixMilli(), "end_timestamp": end.UnixMilli(),
				"count": deribitPage, "sorting": "desc", "historical": true,
			}
			for k, v := range base {
				params[k] = v
			}
			var res struct {
				Trades  []deribitTrade `json:"trades"`
				HasMore bool           `json:"has_more"`
			}
			if err := d.private(ctx, method, params, &res); err != nil {
				return err
			}
			fresh := 0
			seen := map[string]bool{}
			for _, t := range all {
				seen[t.ID] = true
			}
			for _, t := range res.Trades {
				if !seen[t.TradeID] {
					fresh++
					all = append(all, t.trade())
				}
			}
			if !res.HasMore || fresh == 0 || len(res.Trades) == 0 {
				return nil
			}
			if len(all) >= q.Limit*2 { // enough to know the window holds more
				truncated = true
				return nil
			}
			// Newest first: the next page ends where this one did. The
			// boundary millisecond is read again (deduplicated above)
			// so a fill is never skipped.
			end = time.UnixMilli(res.Trades[len(res.Trades)-1].Timestamp)
		}
	}
	if q.Instrument != "" {
		if err := read("private/get_user_trades_by_instrument_and_time", map[string]any{"instrument_name": q.Instrument}); err != nil {
			return TradePage{}, err
		}
	} else {
		for _, c := range deribitCurrencies {
			if err := read("private/get_user_trades_by_currency_and_time", map[string]any{"currency": c, "kind": "option"}); err != nil {
				return TradePage{}, err
			}
		}
	}
	out, cut := finishTrades(all, q.Limit)
	return TradePage{Trades: out, Truncated: truncated || cut}, nil
}

func (d *deribit) Settlements(ctx context.Context, q HistoryQuery) (SettlementPage, error) {
	var all []Settlement
	truncated := false
	currencies := deribitCurrencies
	if q.Instrument != "" {
		currencies = []string{deribitSettleCurrency(q.Instrument)}
	}
	for _, c := range currencies {
		cont := ""
		for {
			params := map[string]any{
				"currency": c, "type": "delivery", "count": 100,
				"search_start_timestamp": q.End.UnixMilli(),
			}
			if cont != "" {
				params["continuation"] = cont
			}
			var res struct {
				Settlements []struct {
					Type       string `json:"type"`
					Timestamp  int64  `json:"timestamp"`
					Instrument string `json:"instrument_name"`
					Position   num    `json:"position"`
					ProfitLoss num    `json:"profit_loss"`
					IndexPrice num    `json:"index_price"`
					MarkPrice  num    `json:"mark_price"`
				} `json:"settlements"`
				Continuation string `json:"continuation"`
			}
			if err := d.private(ctx, "private/get_settlement_history_by_currency", params, &res); err != nil {
				return SettlementPage{}, err
			}
			reachedStart := false
			for _, s := range res.Settlements {
				ts := time.UnixMilli(s.Timestamp).UTC()
				if ts.Before(q.Start) {
					reachedStart = true
					continue
				}
				if ts.After(q.End) || (q.Instrument != "" && s.Instrument != q.Instrument) {
					continue
				}
				all = append(all, Settlement{
					Instrument: s.Instrument, Type: s.Type, Position: float64(s.Position),
					SettlementPrice: float64(s.IndexPrice), RealizedPL: float64(s.ProfitLoss),
					Currency: c, Time: ts,
				})
			}
			if reachedStart || res.Continuation == "" || res.Continuation == "none" || len(res.Settlements) == 0 {
				break
			}
			if len(all) >= q.Limit*2 {
				truncated = true
				break
			}
			cont = res.Continuation
		}
	}
	out, cut := finishSettlements(all, q.Limit)
	return SettlementPage{Settlements: out, Truncated: truncated || cut}, nil
}

// deribitSettleCurrency is the currency an instrument settles in:
// BTC-... in BTC, BTC_USDC-... in USDC.
func deribitSettleCurrency(instrument string) string {
	if c := PriceUnit("deribit", instrument); c != "" {
		return c
	}
	return "BTC"
}
