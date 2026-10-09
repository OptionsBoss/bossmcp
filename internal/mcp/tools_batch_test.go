package mcp

import (
	"context"
	"strings"
	"testing"
	"time"

	api "github.com/OptionsBoss/boss-api"

	"github.com/OptionsBoss/bossmcp/internal/notify"
	"github.com/OptionsBoss/bossmcp/internal/venue"
)

func legs(names ...string) []map[string]any {
	var out []map[string]any
	for i, n := range names {
		side := "buy"
		if i%2 == 1 {
			side = "sell"
		}
		out = append(out, map[string]any{"instrument": n, "side": side, "amount": 0.1, "price": 0.01 + float64(i)/1000})
	}
	return out
}

func batchArgs(orders []map[string]any) map[string]any {
	return map[string]any{"venue": "deribit", "orders": orders}
}

func TestPlaceBatchApprovedOnce(t *testing.T) {
	f := newTradingFixture(t, approve)
	var out batchOut
	call(t, f.cs, "venue_place_orders", batchArgs(legs("BTC-27JUN25-90000-C", "BTC-27JUN25-95000-C", "BTC-27JUN25-100000-C")), &out)
	if len(f.notifier.asked) != 1 {
		t.Fatalf("asked %d times, want exactly one prompt for the batch", len(f.notifier.asked))
	}
	if out.Status != "complete" || len(out.Results) != 3 || len(f.client.placed) != 3 {
		t.Fatalf("out = %+v, placed %d", out, len(f.client.placed))
	}
	for i, r := range f.client.placed {
		if want := "bossmcp-" + out.ConsentID + "-" + string(rune('1'+i)); r.Label != want {
			t.Errorf("leg %d label %q, want %q", i, r.Label, want)
		}
	}
	if f.client.placed[0].Instrument != "BTC-27JUN25-90000-C" || f.client.placed[2].Instrument != "BTC-27JUN25-100000-C" {
		t.Fatalf("not sent in the order given: %+v", f.client.placed)
	}
	// Prompt: every leg named, a Details button.
	asked := f.notifier.asked[0]
	for _, w := range []string{"1. COMPRA", "2. VENDA", "3. COMPRA", "90000-C", "95000-C", "100000-C"} {
		if !strings.Contains(asked.Body, w) {
			t.Errorf("prompt lacks %q:\n%s", w, asked.Body)
		}
	}
	if !strings.Contains(asked.Title, "3 ordens") || !hasAction(asked, "details") {
		t.Fatalf("prompt = %+v", asked)
	}
	// Audit: the call's own line plus one per leg, all on the same consent id.
	var legLines, callLines int
	for _, e := range f.entries(t) {
		switch e.Action {
		case "venue_place_orders":
			callLines++
			if e.Decision != DecisionApproved || e.ConsentID != out.ConsentID {
				t.Errorf("call entry %+v", e)
			}
		case "venue_place_orders.leg":
			legLines++
			if e.ConsentID != out.ConsentID || !strings.Contains(string(e.Params), `"venue":"deribit"`) {
				t.Errorf("leg entry %+v", e)
			}
		}
	}
	if callLines != 1 || legLines != 3 {
		t.Fatalf("audit: %d call, %d leg lines", callLines, legLines)
	}
}

func TestPlaceBatchNotApprovedSendsNothing(t *testing.T) {
	for _, c := range []struct {
		name    string
		consent *Consent
		code    ErrorCode
	}{
		{"rejected", &Consent{Notifier: &fakeNotifier{actions: true, answer: deny}}, CodeConsentDenied},
		{"dismissed", &Consent{Notifier: &fakeNotifier{actions: true, answer: notify.Result{Outcome: notify.Dismissed}}}, CodeConsentDenied},
		{"timeout", &Consent{Notifier: &fakeNotifier{actions: true, wait: true}, Timeout: 50 * time.Millisecond}, CodeConsentTimeout},
		{"no way to ask", &Consent{}, CodeConsentUnavailable},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newTradingFixture(t, approve)
			f.accountFixture = newFixture(t, c.consent, f.trading)
			if code := callErr(t, f.cs, "venue_place_orders", batchArgs(legs("BTC-27JUN25-90000-C", "BTC-27JUN25-95000-C"))); code != c.code {
				t.Fatalf("code %q, want %q", code, c.code)
			}
			if len(f.client.placed) != 0 {
				t.Fatal("orders sent without approval")
			}
			for _, e := range f.entries(t) {
				if strings.HasSuffix(e.Action, ".leg") {
					t.Fatalf("leg audited without approval: %+v", e)
				}
			}
		})
	}
}

func TestPlaceBatchValidationAsksNobody(t *testing.T) {
	f := newTradingFixture(t, approve)
	ok := legs("BTC-27JUN25-90000-C", "BTC-27JUN25-95000-C")
	bad := []map[string]any{
		batchArgs(nil),
		batchArgs(legs("a", "b", "c", "d", "e", "f", "g", "h", "i")),
		batchArgs([]map[string]any{ok[0], {"instrument": "BTC 27JUN", "side": "buy", "amount": 0.1, "price": 0.01}}),
		batchArgs([]map[string]any{ok[0], {"instrument": "X", "side": "long", "amount": 0.1, "price": 0.01}}),
		batchArgs([]map[string]any{ok[0], {"instrument": "X", "side": "buy", "amount": 0, "price": 0.01}}),
		{"venue": "deribit", "orders": ok, "on_error": "retry"},
	}
	for i, args := range bad {
		callInvalid(t, f.cs, "venue_place_orders", args)
		_ = i
	}
	if len(f.notifier.asked) != 0 || f.builds != 0 || len(f.client.placed) != 0 {
		t.Fatalf("invalid batch reached consent (%d), the keychain (%d) or the venue", len(f.notifier.asked), f.builds)
	}
}

func TestPlaceBatchStopsOnRejection(t *testing.T) {
	rej := &venue.Error{Venue: "deribit", Code: "10043", Message: "price_wrong_tick"}
	ls := legs("BTC-27JUN25-90000-C", "BTC-27JUN25-95000-C", "BTC-27JUN25-100000-C")

	f := newTradingFixture(t, approve)
	f.client.failOn = map[string]error{"BTC-27JUN25-95000-C": rej}
	var out batchOut
	call(t, f.cs, "venue_place_orders", batchArgs(ls), &out)
	if out.Status != "partial" || len(f.client.placed) != 1 {
		t.Fatalf("stop: %+v placed %d", out, len(f.client.placed))
	}
	r := out.Results
	if !r[0].OK || r[1].OK || r[1].Error == nil || r[1].Error.Code != CodeVenueError || !r[2].Skipped {
		t.Fatalf("results = %+v", r)
	}

	f = newTradingFixture(t, approve)
	f.client.failOn = map[string]error{"BTC-27JUN25-95000-C": rej}
	args := batchArgs(ls)
	args["on_error"] = "continue"
	call(t, f.cs, "venue_place_orders", args, &out)
	if out.Status != "partial" || len(f.client.placed) != 2 || !out.Results[2].OK {
		t.Fatalf("continue: %+v placed %d", out, len(f.client.placed))
	}

	f = newTradingFixture(t, approve)
	f.client.err = rej
	call(t, f.cs, "venue_place_orders", batchArgs(ls), &out)
	if out.Status != "none_sent" {
		t.Fatalf("all rejected: %+v", out)
	}
}

func TestPlaceBatchMainnetDisabled(t *testing.T) {
	f := newTradingFixture(t, approve)
	f.accounts.SetDefault("deribit", "hedge")
	if code := callErr(t, f.cs, "venue_place_orders", batchArgs(legs("BTC-27JUN25-90000-C"))); code != CodeMainnetDisabled {
		t.Fatalf("code %q", code)
	}
	if len(f.notifier.asked) != 0 || f.builds != 0 {
		t.Fatal("mainnet batch got as far as consent or the keychain")
	}
}

// The prompt carries the whole structure's estimated net, from BOSS's book.
func TestPlaceBatchNetInPromptAndDetails(t *testing.T) {
	var shown string
	window := func(_ context.Context, _, text string) (bool, error) { shown = text; return true, nil }
	f := newTradingFixture(t, notify.Result{Outcome: notify.ActionInvoked, Action: "details"}, window)
	f.accounts.SetDefault("deribit", "hedge")
	f.trading.AllowMainnetOrders = true
	now := time.Now()
	q := func(inst string, strike float64) api.Quote {
		return api.Quote{Exchange: "deribit", Currency: "BTC", Instrument: inst, Right: "call", Strike: strike,
			Expiry: now.Add(720 * time.Hour), Bid: 1200, Ask: 1300, Mid: 1250, BidSize: 5, AskSize: 3,
			Underlying: 100000, UpdatedAt: now, FeeRate: 0.0003, FeeCap: 0.125}
	}
	f.trading.Quotes = newSite(t, []api.Quote{q("BTC-27JUN25-90000-C", 90000), q("BTC-27JUN25-95000-C", 95000)})
	// Buy 0.1 at 0.014 against a 0.013 ask: premium 130 + fee 3 = 133 paid.
	// Sell 0.1 at 0.011 against a 0.012 bid: premium 120 - fee 3 = 117 received.
	args := batchArgs([]map[string]any{
		{"instrument": "BTC-27JUN25-90000-C", "side": "buy", "amount": 0.1, "price": 0.014},
		{"instrument": "BTC-27JUN25-95000-C", "side": "sell", "amount": 0.1, "price": 0.011},
	})
	var out batchOut
	call(t, f.cs, "venue_place_orders", args, &out)
	body := f.notifier.asked[0].Body
	if !strings.Contains(f.notifier.asked[0].Title, "MAINNET") || !strings.Contains(body, "Custo líquido estimado: $16.00") {
		t.Fatalf("prompt = %+v", f.notifier.asked[0])
	}
	if !strings.Contains(shown, "— 2/2 —") || !strings.Contains(shown, "Custo líquido estimado") || len(f.client.placed) != 2 {
		t.Fatalf("details window = %q, placed %d", shown, len(f.client.placed))
	}
}

func TestCancelBatch(t *testing.T) {
	f := newTradingFixture(t, approve)
	var out batchOut
	call(t, f.cs, "venue_cancel_orders", map[string]any{"venue": "deribit", "order_ids": []string{"77"}}, &out)
	if out.Status != "complete" || len(f.client.cancelled) != 1 || len(f.notifier.asked) != 1 || !strings.Contains(f.notifier.asked[0].Body, "77") {
		t.Fatalf("cancel batch: %+v %+v", out, f.notifier.asked)
	}
	// An order the venue doesn't know, or a duplicate, fails before any prompt.
	callInvalid(t, f.cs, "venue_cancel_orders", map[string]any{"venue": "deribit", "order_ids": []string{"77", "77"}})
	if code := callErr(t, f.cs, "venue_cancel_orders", map[string]any{"venue": "deribit", "order_ids": []string{"77", "nope"}}); code != CodeVenueError {
		t.Fatalf("unknown order: %q", code)
	}
	if len(f.notifier.asked) != 1 || len(f.client.cancelled) != 1 {
		t.Fatal("a bad batch reached consent or the venue")
	}
}

func TestAmendBatch(t *testing.T) {
	f := newTradingFixture(t, approve)
	var out batchOut
	call(t, f.cs, "venue_amend_orders", map[string]any{"venue": "deribit", "amendments": []map[string]any{{"order_id": "77", "price": 0.013}}}, &out)
	if out.Status != "complete" || len(f.client.amended) != 1 || f.client.amended[0].Amount != 0.5 || f.client.amended[0].Price != 0.013 {
		t.Fatalf("amend batch: %+v %+v", out, f.client.amended)
	}
	callInvalid(t, f.cs, "venue_amend_orders", map[string]any{"venue": "deribit", "amendments": []map[string]any{{"order_id": "77"}}})
	if len(f.notifier.asked) != 1 {
		t.Fatal("an invalid amendment reached consent")
	}
}
