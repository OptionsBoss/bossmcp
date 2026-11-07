package site

import (
	"context"
	"errors"
	"testing"

	api "github.com/OptionsBoss/boss-api"

	"github.com/OptionsBoss/bossmcp/internal/fakesite"
)

// The client talks /api/v2, sends the pass when there is one, and
// surfaces the site's pass errors as *api.Error with what the user needs.
func TestV2WithPass(t *testing.T) {
	fs := fakesite.New(t)
	fs.Pass, fs.Checkout = "v4.public.good", "https://pay.example/"
	c := New(fs.URL())
	ctx := context.Background()

	// No pass: content works, premium is 402 with the checkout.
	if _, err := c.Markets(ctx); err != nil {
		t.Fatalf("markets without a pass: %v", err)
	}
	_, err := c.Scan(ctx, nil)
	var ce *api.Error
	if !errors.As(err, &ce) || ce.Code != api.CodePassRequired || ce.Checkout != "https://pay.example/" {
		t.Fatalf("scan without a pass: %v", err)
	}
	if got := c.Checkout(ctx); got != "https://pay.example/" {
		t.Errorf("Checkout = %q", got)
	}

	tok := "v4.public.good"
	c.SetPassSource(func() string { return tok })
	if _, err := c.Scan(ctx, nil); err != nil {
		t.Fatalf("scan with the pass: %v", err)
	}
	auths := fs.Auths()
	if auths[len(auths)-1] != "Bearer v4.public.good" {
		t.Errorf("last Authorization = %q", auths[len(auths)-1])
	}
	st, err := c.PassStatus(ctx, "")
	if err != nil || st.Plan != api.PlanProMCP || st.QuotaLimit == 0 {
		t.Errorf("PassStatus = %+v, %v", st, err)
	}
	if _, err := c.PassStatus(ctx, "v4.public.bad"); !errors.As(err, &ce) || ce.Code != api.CodePassInvalid {
		t.Errorf("PassStatus(bad) = %v", err)
	}
	// A pass removed while running: the next call goes without one.
	tok = ""
	if _, err := c.Scan(ctx, nil); !errors.As(err, &ce) || ce.Code != api.CodePassRequired {
		t.Errorf("scan after the pass was removed: %v", err)
	}
	if got := fs.Requests("/api/v1/scan"); len(got) != 3 {
		t.Errorf("scan requests seen as %d (v2 counts under its v1 path)", len(got))
	}
}

// A site older than /api/v2 answers its HTML 404 there: the client moves
// to /api/v1 for good, without the pass, and pass questions say so.
func TestOldSiteFallsBackToV1(t *testing.T) {
	fs := fakesite.New(t)
	fs.NoV2 = true
	c := New(fs.URL())
	c.SetPassSource(func() string { return "v4.public.good" })
	ctx := context.Background()
	if _, err := c.Markets(ctx); err != nil || len(fs.Requests("/api/v1/markets")) != 1 {
		t.Fatalf("markets on an old site: %v (v1 requests %d)", err, len(fs.Requests("/api/v1/markets")))
	}
	if _, err := c.Scan(ctx, nil); err != nil {
		t.Fatalf("scan on an old site: %v", err)
	}
	if len(fs.Auths()) != 0 {
		t.Errorf("the pass went to an old site: %v", fs.Auths())
	}
	if _, err := c.PassStatus(ctx, ""); !errors.Is(err, ErrNoV2) {
		t.Errorf("PassStatus on an old site = %v", err)
	}
}
