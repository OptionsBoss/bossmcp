package mcp

import (
	"context"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// D7/Q5: while paused, every tool -- read-only ones included -- and every
// resource answers "paused" at once, nothing reaches the venue or the
// consent prompt, and the refusal is still in the audit log.
func TestPauseBlocksEverything(t *testing.T) {
	f := newTradingFixture(t, approve)
	changes := 0
	pause := NewPause(func() { changes++ })
	f.accountFixture = newFixtureWith(t, &Consent{Notifier: f.notifier}, f.trading, pause)

	pause.For(time.Hour)
	for name, args := range map[string]map[string]any{
		"trumae_list_strategies": nil,
		"account_list_accounts":  nil,
		"venue_get_balances":     {"venue": "deribit"},
		"venue_place_order":      buyArgs,
		"venue_place_orders":     batchArgs(legs("BTC-27JUN25-90000-C")),
	} {
		if code := callErr(t, f.cs, name, args); code != CodePaused {
			t.Errorf("%s while paused: %q", name, code)
		}
	}
	if _, err := f.cs.ReadResource(context.Background(), &sdk.ReadResourceParams{URI: "trumae://strategies/long-call"}); err == nil {
		t.Error("resource readable while paused")
	}
	if len(f.notifier.asked) != 0 || len(f.client.placed) != 0 || f.builds != 0 {
		t.Fatal("a paused call got past the pause")
	}
	for _, e := range f.entries(t) {
		if e.Reason != string(CodePaused) {
			t.Fatalf("audit entry %+v not marked paused", e)
		}
	}

	pause.Resume()
	var out listAccountsOut
	call(t, f.cs, "account_list_accounts", nil, &out)
	if changes != 2 {
		t.Fatalf("onChange ran %d times, want 2 (pause, resume)", changes)
	}
}

// A timed pause ends on its own and tells the tray.
func TestPauseExpires(t *testing.T) {
	done := make(chan struct{}, 2)
	p := NewPause(func() { done <- struct{}{} })
	p.For(30 * time.Millisecond)
	<-done
	if _, paused := p.Until(); !paused {
		t.Fatal("not paused right after For")
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("timed pause never ended")
	}
	if _, paused := p.Until(); paused {
		t.Fatal("still paused after the timeout")
	}
}
