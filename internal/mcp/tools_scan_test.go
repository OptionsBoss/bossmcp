package mcp

import (
	"fmt"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/trumae/goboss/internal/domain"
	"github.com/trumae/goboss/internal/pool"
	"github.com/trumae/goboss/internal/web"

	"github.com/trumae/goboss/bossmcp/internal/site"
)

// scanSite runs the real BOSS site with a pool the scanner can rank:
// deribit BTC and ETH, one expiry 9 days out, strikes 40..160.
func scanSite(t *testing.T) *site.Client {
	t.Helper()
	p := pool.New()
	expiry := time.Now().Add(9 * 24 * time.Hour)
	for _, ccy := range []string{"BTC", "ETH"} {
		for k := 40.0; k <= 160; k += 10 {
			for _, r := range []domain.Right{domain.Call, domain.Put} {
				name := "C"
				if r == domain.Put {
					name = "P"
				}
				p.Ingest(&domain.OptionQuote{
					Exchange: "deribit", Currency: ccy, Instrument: fmt.Sprintf("%s-%s-%.0f-%s", ccy, expiry.Format("2Jan06"), k, name),
					Right: r, Strike: k, Expiry: expiry, Bid: 0.9, Ask: 1.1, BidSize: 10, AskSize: 10, Cost: 1,
					Underlying: 100, IndexPrice: 100, IV: 60, UpdatedAt: time.Now(),
				})
			}
		}
	}
	s, err := web.NewServer(p, "deribit", "BTC", "", "")
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(s.Routes())
	t.Cleanup(srv.Close)
	return site.New(srv.URL)
}

func TestMarketScan(t *testing.T) {
	src := scanSite(t)
	cs := connectWith(t, Config{Version: "test", Lang: "pt", Site: src})
	var out scanOut
	call(t, cs, "market_scan", map[string]any{"venue": "deribit", "currency": "btc", "min_dte": 1, "limit": 4}, &out)
	if len(out.Candidates) == 0 || len(out.Candidates) > 4 || out.Total < len(out.Candidates) || out.Note == "" {
		t.Fatalf("scan = %+v", out)
	}
	su, _ := url.Parse(out.ScannerURL)
	if su.Path != "/pt/scanner" || su.Query().Get("currency") != "BTC" || su.Query().Get("exchange") != "deribit" {
		t.Fatalf("scanner url = %s", out.ScannerURL)
	}
	for _, c := range out.Candidates {
		u, _ := url.Parse(c.URL)
		if u.Path != "/pt/strategy/"+c.Strategy || u.Query().Get("strike") == "" || u.Query().Get("expiry") == "" || len(c.Legs) == 0 {
			t.Fatalf("candidate %+v url %s", c.ScanCandidate, c.URL)
		}
		for _, l := range c.Legs {
			if !strings.HasPrefix(l.Instrument, "BTC-") {
				t.Fatalf("leg %+v", l)
			}
		}
	}
	callInvalid(t, cs, "market_scan", map[string]any{"direction": "sideways"})
	callInvalid(t, cs, "market_scan", map[string]any{"limit": 50})
}
