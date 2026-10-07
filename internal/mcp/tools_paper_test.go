package mcp

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	api "github.com/OptionsBoss/boss-api"
)

// paperQuotes: the deribit BTC instruments the paper tests trade, so the
// fake site knows them (an unknown one is a 404, as on the real site).
func paperQuotes(exp time.Time) []api.Quote {
	var qs []api.Quote
	for _, k := range []float64{90, 110} {
		for _, r := range []string{"C", "P"} {
			qs = append(qs, api.Quote{Exchange: "deribit", Currency: "BTC", Instrument: fmt.Sprintf("BTC-%d-%.0f-%s", exp.Unix(), k, r),
				Strike: k, Expiry: exp, Bid: 0.9, Ask: 1.1, Mid: 1, Underlying: 100, IndexPrice: 100, UpdatedAt: time.Now()})
		}
	}
	return qs
}

// The paper tools are plumbing between the agent and the site's paper
// API: what they send, what they hand back, and the share link. The
// analysis itself is the site's (and tested there); here the fake site
// answers with a fixed one.
func TestPaperTools(t *testing.T) {
	e1 := time.Now().Add(5 * 24 * time.Hour).Truncate(time.Hour)
	src, fs := newFake(t, paperQuotes(e1))
	pop := 61.5
	fs.Analysis = api.PaperAnalysis{
		Qty: 1, EntryCostUSD: -1.74, Legs: []api.PaperLeg{{Side: "sell"}, {Side: "sell"}},
		Metrics: &api.PaperMetrics{MaxProfitUSD: 1.74, LossUncapped: true, Breakevens: []float64{88.26, 111.74}, PoPPct: &pop},
		Margin:  &api.PaperMargin{Model: "pm", UtilizationPct: 12},
		Signals: []api.PaperSignal{{Kind: "tested", Instrument: "x", Value: 0.9, Message: "Tested leg"}},
	}
	fs.Adjust = api.PaperAdjustments{Keep: &api.PaperCandidate{Key: "keep"}, Total: 6,
		Candidates: []api.PaperCandidate{{Key: "a"}, {Key: "b"}, {Key: "c"}, {Key: "d"}, {Key: "e"}, {Key: "f"}}}
	cs := connectWith(t, Config{Version: "test", Lang: "en", Site: src})
	inst := func(k float64, r string) string { return fmt.Sprintf("BTC-%d-%.0f-%s", e1.Unix(), k, r) }
	legs := []map[string]any{{"instrument": inst(110, "C"), "side": "sell"}, {"instrument": inst(90, "P"), "side": "sell"}}

	var a paperAnalyzeOut
	call(t, cs, "paper_analyze", map[string]any{"venue": "deribit", "currency": "btc", "legs": legs,
		"collateral_usd": 1000, "strategy": "short-strangle"}, &a)
	if len(a.Legs) != 2 || a.Metrics == nil || a.Margin == nil || a.Signals[0].Kind != "tested" || a.Note == "" || a.Position == nil {
		t.Fatalf("analysis = %+v", a.PaperAnalysis)
	}
	sent := fs.Requests(api.Prefix + "paper/analyze")[0]
	var sentLegs []api.PaperLegInput
	json.Unmarshal([]byte(sent.Get("legs")), &sentLegs)
	if sent.Get("exchange") != "deribit" || sent.Get("currency") != "BTC" || sent.Get("collateral") != "1000" ||
		len(sentLegs) != 2 || sentLegs[0].Instrument != inst(110, "C") || sentLegs[0].Side != "sell" || sent.Get("lang") != "en" {
		t.Fatalf("sent %v", sent)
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

	// The returned position goes back as is, in the requested language.
	var again paperAnalyzeOut
	call(t, cs, "paper_analyze", map[string]any{"position": a.Position, "lang": "pt"}, &again)
	resent := fs.Requests(api.Prefix + "paper/analyze")[1]
	var back map[string]any
	if json.Unmarshal([]byte(resent.Get("p")), &back) != nil || back["x"] != "deribit" || resent.Get("lang") != "pt" || resent.Get("legs") != "" {
		t.Fatalf("re-analysis sent %v", resent)
	}

	// Legs are priced into a position first, then that exact position goes
	// to the adjust engine.
	var adj paperAdjustOut
	call(t, cs, "paper_suggest_adjustments", map[string]any{"venue": "deribit", "currency": "BTC", "legs": legs, "limit": 4}, &adj)
	asked := fs.Requests(api.Prefix + "paper/adjust")[0]
	if adj.Mode != "adjust" || adj.Keep == nil || len(adj.Candidates) != 4 || adj.Total != 6 || !strings.Contains(adj.URL, "#share=") ||
		asked.Get("p") == "" || asked.Get("limit") != "4" {
		t.Fatalf("adjustments = %+v, sent %v", adj.PaperAdjustments, asked)
	}
	var roll paperAdjustOut
	call(t, cs, "paper_suggest_adjustments", map[string]any{"position": a.Position, "mode": "roll"}, &roll)
	if roll.Mode != "roll" || fs.Requests(api.Prefix + "paper/adjust")[1].Get("mode") != "roll" {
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
