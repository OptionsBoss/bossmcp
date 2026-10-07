package site

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	api "github.com/OptionsBoss/boss-api"

	"github.com/OptionsBoss/bossmcp/internal/fakesite"
)

// Tests run the client against fakesite: the BOSS site's real recorded
// content answers, and a programmable market.
func serve(t *testing.T) (*Client, *fakesite.Site) {
	t.Helper()
	fs := fakesite.New(t)
	return New(fs.URL() + "/"), fs
}

func TestContentRoundTrip(t *testing.T) {
	c, _ := serve(t)
	ctx := context.Background()
	list, err := c.Strategies(ctx, "pt")
	if err != nil || len(list) < 50 || list[0].Slug != "long-call" || !strings.HasSuffix(list[0].Name, "(Long Call)") {
		t.Fatalf("strategies: %v %d", err, len(list))
	}
	if a, err := c.Article(ctx, "greeks/delta", "en"); err != nil || a.Key != "greeks/delta" {
		t.Fatalf("article key: %+v %v", a, err)
	}
	if a, err := c.Article(ctx, "delta", "en"); err != nil || a.Key != "greeks/delta" {
		t.Fatalf("concept key: %+v %v", a, err)
	}
	if g, err := c.Glossary(ctx, "Capped / Uncapped", "en"); err != nil || g.Concept != "capped-uncapped" {
		t.Fatalf("glossary term with a slash: %+v %v", g, err)
	}
	if r, err := c.Search(ctx, "condor", "en"); err != nil || len(r) == 0 {
		t.Fatalf("search: %v", err)
	}
}

func TestContentIsCachedQuotesAreNot(t *testing.T) {
	c, fs := serve(t)
	now := time.Now()
	fs.Quotes = []api.Quote{{Exchange: "deribit", Currency: "BTC", Instrument: "BTC-1JAN30-100000-C",
		Expiry: now.Add(720 * time.Hour), Strike: 100000, Bid: 1, Ask: 2, Underlying: 100000, UpdatedAt: now}}
	ctx := context.Background()
	c.Strategy(ctx, "long-call", "en")
	c.Strategy(ctx, "long-call", "en")
	path := api.Prefix + "strategies/long-call"
	if n := len(fs.Requests(path)); n != 1 {
		t.Fatalf("content fetched %d times, want 1 (cached)", n)
	}
	c.now = func() time.Time { return now.Add(contentTTL + time.Second) }
	c.Strategy(ctx, "long-call", "en")
	if len(fs.Requests(path)) != 2 {
		t.Fatal("cache never expires")
	}
	for range 2 {
		if q, err := c.Quote(ctx, "deribit", "BTC-1JAN30-100000-C"); err != nil || q.Ask != 2 {
			t.Fatalf("quote: %+v %v", q, err)
		}
	}
	if n := len(fs.Requests(api.Prefix + "quote")); n != 2 {
		t.Fatalf("quote served from cache (%d requests)", n)
	}
}

func TestErrors(t *testing.T) {
	c, _ := serve(t)
	ctx := context.Background()
	_, err := c.Strategy(ctx, "nope", "en")
	if !IsNotFound(err) {
		t.Fatalf("missing strategy: %v", err)
	}
	var ce *api.Error
	if _, err := c.Strategies(ctx, "fr"); !errors.As(err, &ce) || ce.Code != api.CodeInvalidArgument {
		t.Fatalf("bad lang: %v", err)
	}

	down := New("http://127.0.0.1:1")
	var u *Unavailable
	if _, err := down.Strategies(ctx, "en"); !errors.As(err, &u) {
		t.Fatalf("unreachable site: %v", err)
	}
	// A site that answers, but not with the API (an old build, a portal).
	html := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("<html>hello</html>"))
	}))
	defer html.Close()
	if _, err := New(html.URL).Strategies(ctx, "en"); !errors.As(err, &u) {
		t.Fatalf("non-API response: %v", err)
	}
}
