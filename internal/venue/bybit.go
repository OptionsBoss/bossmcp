package venue

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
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

// Bybit v5 (bybit-exchange.github.io/docs/v5): history here, orders and
// account in bybit_trade.go. A request is signed with X-BAPI-SIGN =
// hex(HMAC-SHA256(secret, timestamp + apiKey + recvWindow + payload)),
// the payload being a GET's query string or a POST's JSON body, exactly
// as sent.
//
//   - fills: GET /v5/execution/list?category=option, at most 7 days per
//     request, so a longer window is read in 7-day slices from the
//     newest back; paged by nextPageCursor;
//   - expiries and exercises: GET /v5/asset/delivery-record, newest
//     first, no time filter, paged by cursor until older than the window.
var bybitBase = map[secrets.Network]string{
	secrets.Testnet: "https://api-testnet.bybit.com",
	secrets.Mainnet: "https://api.bybit.com",
}

const (
	bybitRecvWindow = "5000"
	bybitSlice      = 7 * 24 * time.Hour
)

type bybit struct {
	base string
	http *http.Client
	cred secrets.Credential
	now  func() time.Time
}

func newBybit(base string, cred secrets.Credential) *bybit {
	return &bybit{base: base, cred: cred, http: &http.Client{Timeout: 15 * time.Second}, now: time.Now}
}

func (b *bybit) get(ctx context.Context, path string, q url.Values, out any) error {
	return b.call(ctx, http.MethodGet, path, q, nil, out)
}

func (b *bybit) post(ctx context.Context, path string, body any, out any) error {
	return b.call(ctx, http.MethodPost, path, nil, body, out)
}

// call signs and sends one request: a GET signs its query string, a POST
// its JSON body, both exactly as sent. Once it's on the wire, anything
// short of a readable answer is an UncertainError.
func (b *bybit) call(ctx context.Context, method, path string, q url.Values, body any, out any) error {
	query := q.Encode()
	var payload []byte
	signed := query
	if body != nil {
		var err error
		if payload, err = json.Marshal(body); err != nil {
			return err
		}
		signed = string(payload)
	}
	ts := strconv.FormatInt(b.now().UnixMilli(), 10)
	mac := hmac.New(sha256.New, []byte(b.cred.Secret))
	mac.Write([]byte(ts + b.cred.APIKey + bybitRecvWindow + signed))
	u := b.base + "/v5/" + path
	if query != "" {
		u += "?" + query
	}
	req, err := http.NewRequestWithContext(ctx, method, u, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("X-BAPI-API-KEY", b.cred.APIKey)
	req.Header.Set("X-BAPI-TIMESTAMP", ts)
	req.Header.Set("X-BAPI-RECV-WINDOW", bybitRecvWindow)
	req.Header.Set("X-BAPI-SIGN", hex.EncodeToString(mac.Sum(nil)))
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := b.http.Do(req)
	if err != nil {
		return &UncertainError{Venue: "bybit", Method: path, Err: err}
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return &UncertainError{Venue: "bybit", Method: path, Err: err}
	}
	var env struct {
		RetCode int             `json:"retCode"`
		RetMsg  string          `json:"retMsg"`
		Result  json.RawMessage `json:"result"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return &UncertainError{Venue: "bybit", Method: path, Err: fmt.Errorf("HTTP %s, unreadable body", resp.Status)}
	}
	if env.RetCode != 0 {
		return answerError("bybit", path, strconv.Itoa(env.RetCode), env.RetMsg)
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(env.Result, out); err != nil {
		return &UncertainError{Venue: "bybit", Method: path, Err: fmt.Errorf("decoding result: %w", err)}
	}
	return nil
}

// bybitQuote is the settlement currency named at the end of a Bybit
// option symbol ("BTC-27JUN25-100000-C-USDT"); older symbols have none
// and settle in USDC.
func bybitQuote(symbol string) string {
	if p := strings.Split(symbol, "-"); len(p) == 5 {
		return p[4]
	}
	return "USDC"
}

func (b *bybit) Trades(ctx context.Context, q HistoryQuery) (TradePage, error) {
	var all []Trade
	truncated := false
	for end := q.End; end.After(q.Start); end = end.Add(-bybitSlice) {
		start := end.Add(-bybitSlice)
		if start.Before(q.Start) {
			start = q.Start
		}
		v := url.Values{}
		v.Set("category", "option")
		v.Set("startTime", strconv.FormatInt(start.UnixMilli(), 10))
		v.Set("endTime", strconv.FormatInt(end.UnixMilli(), 10))
		v.Set("limit", "100")
		if q.Instrument != "" {
			v.Set("symbol", q.Instrument)
		}
		for {
			var res struct {
				List []struct {
					Symbol      string `json:"symbol"`
					ExecID      string `json:"execId"`
					OrderID     string `json:"orderId"`
					OrderLinkID string `json:"orderLinkId"`
					Side        string `json:"side"`
					ExecPrice   num    `json:"execPrice"`
					ExecQty     num    `json:"execQty"`
					ExecFee     num    `json:"execFee"`
					ExecTime    num    `json:"execTime"`
					IsMaker     bool   `json:"isMaker"`
					IndexPrice  num    `json:"indexPrice"`
					ExecType    string `json:"execType"`
				} `json:"list"`
				NextPageCursor string `json:"nextPageCursor"`
			}
			if err := b.get(ctx, "execution/list", v, &res); err != nil {
				return TradePage{}, err
			}
			for _, r := range res.List {
				if r.ExecType != "" && r.ExecType != "Trade" {
					continue // funding, settlement rows etc. are not fills
				}
				liq := "taker"
				if r.IsMaker {
					liq = "maker"
				}
				all = append(all, Trade{
					ID: r.ExecID, OrderID: r.OrderID, Instrument: r.Symbol, Side: strings.ToLower(r.Side),
					Price: float64(r.ExecPrice), Amount: float64(r.ExecQty), Fee: float64(r.ExecFee),
					FeeCurrency: bybitQuote(r.Symbol), Liquidity: liq, IndexPrice: float64(r.IndexPrice),
					Label: r.OrderLinkID, Time: time.UnixMilli(int64(r.ExecTime)).UTC(),
				})
			}
			if res.NextPageCursor == "" || len(res.List) == 0 {
				break
			}
			v.Set("cursor", res.NextPageCursor)
		}
		if len(all) >= q.Limit*2 {
			truncated = true
			break
		}
	}
	out, cut := finishTrades(all, q.Limit)
	return TradePage{Trades: out, Truncated: truncated || cut}, nil
}

func (b *bybit) Settlements(ctx context.Context, q HistoryQuery) (SettlementPage, error) {
	var all []Settlement
	truncated := false
	v := url.Values{}
	v.Set("category", "option")
	v.Set("limit", "50")
	if q.Instrument != "" {
		v.Set("symbol", q.Instrument)
	}
	for {
		var res struct {
			List []struct {
				DeliveryTime  num    `json:"deliveryTime"`
				Symbol        string `json:"symbol"`
				Side          string `json:"side"`
				Position      num    `json:"position"`
				DeliveryPrice num    `json:"deliveryPrice"`
				Fee           num    `json:"fee"`
				DeliveryRpl   num    `json:"deliveryRpl"`
			} `json:"list"`
			NextPageCursor string `json:"nextPageCursor"`
		}
		if err := b.get(ctx, "asset/delivery-record", v, &res); err != nil {
			return SettlementPage{}, err
		}
		reachedStart := false
		for _, r := range res.List {
			ts := time.UnixMilli(int64(r.DeliveryTime)).UTC()
			if ts.Before(q.Start) {
				reachedStart = true
				continue
			}
			if ts.After(q.End) {
				continue
			}
			pos := float64(r.Position)
			if strings.EqualFold(r.Side, "sell") {
				pos = -pos
			}
			all = append(all, Settlement{
				ID: r.Symbol + "@" + strconv.FormatInt(ts.UnixMilli(), 10), Instrument: r.Symbol, Type: "delivery",
				Position: pos, SettlementPrice: float64(r.DeliveryPrice), RealizedPL: float64(r.DeliveryRpl),
				Fee: float64(r.Fee), Currency: bybitQuote(r.Symbol), Time: ts,
			})
		}
		if reachedStart || res.NextPageCursor == "" || len(res.List) == 0 {
			break
		}
		if len(all) >= q.Limit*2 {
			truncated = true
			break
		}
		v.Set("cursor", res.NextPageCursor)
	}
	out, cut := finishSettlements(all, q.Limit)
	return SettlementPage{Settlements: out, Truncated: truncated || cut}, nil
}
