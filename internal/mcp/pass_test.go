package mcp

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	api "github.com/OptionsBoss/boss-api"

	"github.com/OptionsBoss/bossmcp/internal/fakesite"
	"github.com/OptionsBoss/bossmcp/internal/site"
)

func TestMembership(t *testing.T) {
	ctx := context.Background()
	fs := fakesite.New(t)
	fs.Pass, fs.Checkout = "v4.public.good", "https://pay.example/"
	c := site.New(fs.URL())
	tok := ""
	c.SetPassSource(func() string { return tok })
	now := time.Date(2026, 11, 7, 12, 0, 0, 0, time.UTC)
	m := &Membership{Site: c, Now: func() time.Time { return now }}

	var e *Error
	if err := m.Check(ctx); !errors.As(err, &e) || e.Code != CodePassRequired ||
		!strings.Contains(e.Message, "https://pay.example/") || !strings.Contains(e.Message, "BOSS pass") {
		t.Fatalf("no pass: %v", err)
	}
	tok = "v4.public.good"
	fs.Plan = api.PlanPro
	if err := m.Check(ctx); !errors.As(err, &e) || e.Code != CodePlanRequired {
		t.Fatalf("pro pass: %v", err)
	}
	fs.Plan = ""
	if err := m.Check(ctx); err != nil {
		t.Fatalf("pro_mcp pass: %v", err)
	}
	// A yes is remembered for a while...
	tok = ""
	if err := m.Check(ctx); err != nil {
		t.Errorf("within the TTL: %v", err)
	}
	// ...and asked again after it.
	now = now.Add(11 * time.Minute)
	if err := m.Check(ctx); err == nil {
		t.Error("past the TTL, a removed pass still allowed orders")
	}

	old := fakesite.New(t)
	old.NoV2 = true
	oc := site.New(old.URL())
	oc.Markets(ctx) // finds out it's an old site
	if err := (&Membership{Site: oc}).Check(ctx); err != nil {
		t.Errorf("a site older than passes has nothing to check: %v", err)
	}
}

// Placing an order needs the pass; cancelling never does.
func TestOrdersNeedPassCancelDoesnt(t *testing.T) {
	f := newTradingFixture(t, approve)
	fs := fakesite.New(t)
	fs.Pass = "v4.public.good"
	f.trading.Membership = &Membership{Site: site.New(fs.URL())}
	if code := callErr(t, f.cs, "venue_place_order", buyArgs); code != CodePassRequired {
		t.Fatalf("place without a pass: %q", code)
	}
	if len(f.client.placed) != 0 || len(f.notifier.asked) != 0 {
		t.Fatal("an order went to consent (or out) without a pass")
	}
	batch := map[string]any{"venue": "deribit", "orders": []map[string]any{{"instrument": inst, "side": "buy", "amount": 0.5, "price": 0.0125}}}
	if code := callErr(t, f.cs, "venue_place_orders", batch); code != CodePassRequired {
		t.Fatalf("batch without a pass: %q", code)
	}
	var out orderOut
	call(t, f.cs, "venue_cancel_order", map[string]any{"venue": "deribit", "order_id": "77"}, &out)
}
