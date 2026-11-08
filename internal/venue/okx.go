package venue

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/OptionsBoss/bossmcp/internal/secrets"
)

// OKX, read-only (www.okx.com/docs-v5). There is no order adapter for
// OKX; this client only reads history. Requests are signed with
// OK-ACCESS-SIGN = base64(HMAC-SHA256(secret, timestamp + method +
// requestPath-with-query + body)), next to OK-ACCESS-KEY, -TIMESTAMP
// (ISO 8601, milliseconds, UTC) and -PASSPHRASE. The demo ("testnet")
// trading environment is the same host with "x-simulated-trading: 1" and
// demo API keys.
//
//   - fills: GET /api/v5/trade/fills-history?instType=OPTION, newest
//     first, paged by billId with "after";
//   - expiries and exercises: GET /api/v5/account/bills-archive with
//     type=3 (delivery), same paging.
//
// OKX reports fees negative when charged; Fee here is flipped to the
// package convention (positive = paid).
const okxBase = "https://www.okx.com"

const okxPage = 100

type okx struct {
	base string
	demo bool
	http *http.Client
	cred secrets.Credential
	now  func() time.Time
}

func newOKX(base string, demo bool, cred secrets.Credential) *okx {
	return &okx{base: base, demo: demo, cred: cred, http: &http.Client{Timeout: 15 * time.Second}, now: time.Now}
}

func (o *okx) get(ctx context.Context, path string, q url.Values, out any) error {
	reqPath := "/api/v5/" + path + "?" + q.Encode()
	ts := o.now().UTC().Format("2006-01-02T15:04:05.000Z")
	mac := hmac.New(sha256.New, []byte(o.cred.Secret))
	mac.Write([]byte(ts + http.MethodGet + reqPath))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, o.base+reqPath, nil)
	if err != nil {
		return err
	}
	req.Header.Set("OK-ACCESS-KEY", o.cred.APIKey)
	req.Header.Set("OK-ACCESS-SIGN", base64.StdEncoding.EncodeToString(mac.Sum(nil)))
	req.Header.Set("OK-ACCESS-TIMESTAMP", ts)
	req.Header.Set("OK-ACCESS-PASSPHRASE", o.cred.Passphrase)
	if o.demo {
		req.Header.Set("x-simulated-trading", "1")
	}
	resp, err := o.http.Do(req)
	if err != nil {
		return fmt.Errorf("okx %s: %w", path, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return fmt.Errorf("okx %s: %w", path, err)
	}
	var env struct {
		Code string          `json:"code"`
		Msg  string          `json:"msg"`
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return fmt.Errorf("okx %s: HTTP %s, unreadable body", path, resp.Status)
	}
	if env.Code != "0" {
		return &Error{Venue: "okx", Code: env.Code, Message: env.Msg}
	}
	if err := json.Unmarshal(env.Data, out); err != nil {
		return fmt.Errorf("okx %s: decoding result: %w", path, err)
	}
	return nil
}

func (o *okx) window(q HistoryQuery) url.Values {
	v := url.Values{}
	v.Set("instType", "OPTION")
	v.Set("begin", strconv.FormatInt(q.Start.UnixMilli(), 10))
	v.Set("end", strconv.FormatInt(q.End.UnixMilli(), 10))
	v.Set("limit", strconv.Itoa(okxPage))
	if q.Instrument != "" {
		v.Set("instId", q.Instrument)
	}
	return v
}

func (o *okx) Trades(ctx context.Context, q HistoryQuery) (TradePage, error) {
	var all []Trade
	truncated := false
	v := o.window(q)
	for {
		var rows []struct {
			InstID    string `json:"instId"`
			TradeID   string `json:"tradeId"`
			OrdID     string `json:"ordId"`
			BillID    string `json:"billId"`
			ClOrdID   string `json:"clOrdId"`
			FillPx    num    `json:"fillPx"`
			FillSz    num    `json:"fillSz"`
			Side      string `json:"side"`
			Fee       num    `json:"fee"`
			FeeCcy    string `json:"feeCcy"`
			Ts        num    `json:"ts"`
			ExecType  string `json:"execType"`
			FillIdxPx num    `json:"fillIdxPx"`
			FillPnl   string `json:"fillPnl"`
		}
		if err := o.get(ctx, "trade/fills-history", v, &rows); err != nil {
			return TradePage{}, err
		}
		for _, r := range rows {
			t := Trade{
				ID: r.TradeID, OrderID: r.OrdID, Instrument: r.InstID, Side: r.Side,
				Price: float64(r.FillPx), Amount: float64(r.FillSz), Fee: -float64(r.Fee), FeeCurrency: r.FeeCcy,
				IndexPrice: float64(r.FillIdxPx), Label: r.ClOrdID, Time: time.UnixMilli(int64(r.Ts)).UTC(),
			}
			switch r.ExecType {
			case "M":
				t.Liquidity = "maker"
			case "T":
				t.Liquidity = "taker"
			}
			if f, err := strconv.ParseFloat(r.FillPnl, 64); err == nil && r.FillPnl != "" {
				t.RealizedPL, t.PLCurrency = pf(f), r.FeeCcy
			}
			all = append(all, t)
		}
		if len(rows) < okxPage {
			break
		}
		if len(all) >= q.Limit*2 {
			truncated = true
			break
		}
		v.Set("after", rows[len(rows)-1].BillID)
	}
	out, cut := finishTrades(all, q.Limit)
	return TradePage{Trades: out, Truncated: truncated || cut}, nil
}

func (o *okx) Settlements(ctx context.Context, q HistoryQuery) (SettlementPage, error) {
	var all []Settlement
	truncated := false
	v := o.window(q)
	v.Set("type", "3") // delivery: expiry and exercise
	for {
		var rows []struct {
			BillID  string `json:"billId"`
			InstID  string `json:"instId"`
			Ts      num    `json:"ts"`
			Pnl     num    `json:"pnl"`
			Fee     num    `json:"fee"`
			Ccy     string `json:"ccy"`
			Sz      num    `json:"sz"`
			Px      num    `json:"px"`
			SubType string `json:"subType"`
		}
		if err := o.get(ctx, "account/bills-archive", v, &rows); err != nil {
			return SettlementPage{}, err
		}
		for _, r := range rows {
			all = append(all, Settlement{
				ID: r.BillID, Instrument: r.InstID, Type: "delivery", Detail: r.SubType,
				Position: float64(r.Sz), SettlementPrice: float64(r.Px),
				RealizedPL: float64(r.Pnl), Fee: -float64(r.Fee), Currency: strings.ToUpper(r.Ccy),
				Time: time.UnixMilli(int64(r.Ts)).UTC(),
			})
		}
		if len(rows) < okxPage {
			break
		}
		if len(all) >= q.Limit*2 {
			truncated = true
			break
		}
		v.Set("after", rows[len(rows)-1].BillID)
	}
	out, cut := finishSettlements(all, q.Limit)
	return SettlementPage{Settlements: out, Truncated: truncated || cut}, nil
}
