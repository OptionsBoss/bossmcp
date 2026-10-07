package mcp

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/trumae/goboss/internal/domain"
	"github.com/trumae/goboss/internal/pool"
	"github.com/trumae/goboss/internal/web"

	"github.com/trumae/goboss/bossmcp/internal/site"
)

// paperSite runs the real BOSS site (internal/web, where the paper API
// lives) in process, on a deribit BTC pool with two expiries; the near
// one's options all have |delta| 0.9, so short legs there are "tested".
func paperSite(t *testing.T) (*site.Client, time.Time) {
	t.Helper()
	p := pool.New()
	now := time.Now()
	e1, e2 := now.Add(5*24*time.Hour).Truncate(time.Hour), now.Add(12*24*time.Hour).Truncate(time.Hour)
	for _, exp := range []time.Time{e1, e2} {
		for k := 80.0; k <= 120; k += 10 {
			for _, r := range []domain.Right{domain.Call, domain.Put} {
				name, d := "C", 0.9
				if r == domain.Put {
					name, d = "P", -0.9
				}
				p.Ingest(&domain.OptionQuote{
					Exchange: "deribit", Currency: "BTC", Instrument: fmt.Sprintf("BTC-%d-%.0f-%s", exp.Unix(), k, name),
					Right: r, Strike: k, Expiry: exp, Bid: 0.9, Ask: 1.1, Cost: 1, Mark: 1, BidSize: 10, AskSize: 10,
					Underlying: 100, IndexPrice: 100, IV: 50, Greeks: domain.Greeks{Delta: d, Theta: -0.1}, UpdatedAt: now,
				})
			}
		}
	}
	s, err := web.NewServer(p, "deribit", "BTC", "", "")
	if err != nil {
		t.Fatal(err)
	}
	s.SetTracked([]string{"deribit"}, []string{"BTC"})
	srv := httptest.NewServer(s.Routes())
	t.Cleanup(srv.Close)
	return site.New(srv.URL), e1
}

func TestPaperTools(t *testing.T) {
	src, e1 := paperSite(t)
	cs := connectWith(t, Config{Version: "test", Lang: "en", Site: src})
	inst := func(k float64, r string) string { return fmt.Sprintf("BTC-%d-%.0f-%s", e1.Unix(), k, r) }
	legs := []map[string]any{{"instrument": inst(110, "C"), "side": "sell"}, {"instrument": inst(90, "P"), "side": "sell"}}

	var a paperAnalyzeOut
	call(t, cs, "paper_analyze", map[string]any{"venue": "deribit", "currency": "BTC", "legs": legs,
		"collateral_usd": 1000, "strategy": "short-strangle"}, &a)
	if len(a.Legs) != 2 || a.Metrics == nil || a.Margin == nil || len(a.Signals) == 0 || a.Signals[0].Kind != "tested" || a.Note == "" {
		t.Fatalf("analysis = %+v", a.PaperAnalysis)
	}

	// The link is the site's own share link: /paper#share= + base64url of
	// the record boss.js's validPaperRecord accepts.
	head, frag, ok := strings.Cut(a.URL, "#share=")
	if !ok || head != src.URL()+"/paper" {
		t.Fatalf("url = %q", a.URL)
	}
	raw, err := base64.RawURLEncoding.DecodeString(frag)
	if err != nil {
		t.Fatal(err)
	}
	var rec struct {
		ID, Slug, Name, Query string
		Pos                   struct {
			Q float64           `json:"q"`
			L []json.RawMessage `json:"l"`
		}
	}
	if err := json.Unmarshal(raw, &rec); err != nil || rec.ID == "" || rec.Slug != "short-strangle" ||
		rec.Name != "Short Strangle" || len(rec.Pos.L) != 2 || rec.Pos.Q <= 0 || rec.Query != "currency=BTC&exchange=deribit" {
		t.Fatalf("share record = %+v (%v)", rec, err)
	}

	// The returned position analyzes again as is.
	pos := a.Position
	var again paperAnalyzeOut
	call(t, cs, "paper_analyze", map[string]any{"position": pos, "lang": "pt"}, &again)
	if again.EntryCostUSD != a.EntryCostUSD || again.Signals[0].Message == a.Signals[0].Message {
		t.Fatalf("re-analysis = %+v", again.PaperAnalysis)
	}

	var adj paperAdjustOut
	call(t, cs, "paper_suggest_adjustments", map[string]any{"venue": "deribit", "currency": "BTC", "legs": legs, "limit": 4}, &adj)
	if adj.Mode != "adjust" || adj.Keep == nil || len(adj.Candidates) == 0 || len(adj.Candidates) > 4 || !strings.Contains(adj.URL, "#share=") {
		t.Fatalf("adjustments = %+v", adj.PaperAdjustments)
	}
	var roll paperAdjustOut
	call(t, cs, "paper_suggest_adjustments", map[string]any{"position": pos, "mode": "roll"}, &roll)
	if roll.Mode != "roll" {
		t.Fatalf("roll = %+v", roll.PaperAdjustments)
	}

	if code := callErr(t, cs, "paper_analyze", map[string]any{"venue": "deribit"}); code != CodeInvalidArgument {
		t.Errorf("no legs: %q", code)
	}
	if code := callErr(t, cs, "paper_analyze", map[string]any{"venue": "deribit", "currency": "BTC",
		"legs": []map[string]any{{"instrument": "BTC-NOPE", "side": "buy"}}}); code != CodeNotFound {
		t.Errorf("unknown instrument: %q", code)
	}
	callInvalid(t, cs, "paper_analyze", map[string]any{"venue": "deribit", "currency": "BTC",
		"legs": []map[string]any{{"instrument": inst(110, "C"), "side": "short"}}})
}
