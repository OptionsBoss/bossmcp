package mcp

import (
	"net/url"
	"testing"
	"time"

	api "github.com/OptionsBoss/boss-api"
)

// market_scan is plumbing over the site's /api/v1/scan: the filters it
// sends, the links it builds and the limits it enforces. The ranking is
// the site's (and tested there); the fake site returns a fixed one.
func TestMarketScan(t *testing.T) {
	src, fs := newFake(t, nil)
	expiry := time.Now().Add(9 * 24 * time.Hour)
	cand := func(slug string) api.ScanCandidate {
		return api.ScanCandidate{Strategy: slug, Exchange: "deribit", Currency: "BTC", Expiry: expiry,
			Strike: 100, Legs: []api.ScanLeg{{Instrument: "BTC-X-100-C", Side: "sell", Ratio: 1}},
			Path: "/strategy/" + slug + "?currency=BTC&exchange=deribit&expiry=123&strike=100"}
	}
	fs.Scan = api.ScanResult{Total: 30, ComputedAt: time.Now().Add(-12 * time.Second),
		ScannerPath: "/scanner?currency=BTC&exchange=deribit&min_dte=1",
		Candidates:  []api.ScanCandidate{cand("short-iron-condor"), cand("short-strangle"), cand("long-call"), cand("covered-call"), cand("bull-put-spread")}}
	cs := connectWith(t, Config{Version: "test", Lang: "pt", Site: src})

	var out scanOut
	call(t, cs, "market_scan", map[string]any{"venue": "deribit", "currency": "btc", "direction": "neutral", "min_dte": 1, "limit": 4, "sort": "credit"}, &out)
	sent := fs.Requests(api.Prefix + "scan")[0]
	if sent.Get("exchange") != "deribit" || sent.Get("currency") != "BTC" || sent.Get("direction") != "neutral" ||
		sent.Get("min_dte") != "1" || sent.Get("sort") != "credit" || sent.Get("desc") != "1" || sent.Get("limit") != "4" || sent.Get("lang") != "pt" {
		t.Fatalf("sent %v", sent)
	}
	if len(out.Candidates) != 4 || out.Total != 30 || out.Note == "" || out.AgeSeconds < 10 {
		t.Fatalf("scan = %+v", out)
	}
	su, _ := url.Parse(out.ScannerURL)
	if su.Path != "/pt/scanner" || su.Query().Get("currency") != "BTC" || su.Query().Get("exchange") != "deribit" {
		t.Fatalf("scanner url = %s", out.ScannerURL)
	}
	for _, c := range out.Candidates {
		u, _ := url.Parse(c.URL)
		if u.Path != "/pt/strategy/"+c.Strategy || u.Query().Get("strike") != "100" || u.Query().Get("expiry") != "123" || len(c.Legs) == 0 {
			t.Fatalf("candidate %+v url %s", c.ScanCandidate, c.URL)
		}
	}

	// Ascending asks for no desc; no sort sends neither.
	call(t, cs, "market_scan", map[string]any{"sort": "dte", "ascending": true}, &out)
	if q := fs.Requests(api.Prefix + "scan")[1]; q.Get("sort") != "dte" || q.Has("desc") || q.Get("limit") != "10" {
		t.Fatalf("ascending sent %v", q)
	}
	callInvalid(t, cs, "market_scan", map[string]any{"direction": "sideways"})
	callInvalid(t, cs, "market_scan", map[string]any{"limit": 50})
}
