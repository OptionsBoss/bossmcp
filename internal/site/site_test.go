package site

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/trumae/goboss/internal/api"
	"github.com/trumae/goboss/internal/api/apiserver"
	"github.com/trumae/goboss/internal/domain"
	"github.com/trumae/goboss/internal/pool"
	"github.com/trumae/goboss/internal/strategy"
)

// Tests run the client against the real API handler (internal/api/apiserver) in
// process -- what trumae.tech serves, minus the network.
func serve(t *testing.T, p *pool.Pool) (*Client, *atomic.Int64) {
	t.Helper()
	var hits atomic.Int64
	h := apiserver.Handler(p)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return New(srv.URL + "/"), &hits
}

func TestContentRoundTrip(t *testing.T) {
	c, _ := serve(t, nil)
	ctx := context.Background()
	list, err := c.Strategies(ctx, "pt")
	if err != nil || len(list) != len(strategy.Strategies) || list[0].Name != strategy.Localized(strategy.Strategies[0], "pt").Name {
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
	p := pool.New()
	now := time.Now()
	p.Ingest(&domain.OptionQuote{Exchange: "deribit", Currency: "BTC", Instrument: "BTC-1JAN30-100000-C",
		Expiry: now.Add(720 * time.Hour), Strike: 100000, Bid: 1, Ask: 2, Underlying: 100000, UpdatedAt: now})
	c, hits := serve(t, p)
	ctx := context.Background()
	c.Strategy(ctx, "long-call", "en")
	c.Strategy(ctx, "long-call", "en")
	if hits.Load() != 1 {
		t.Fatalf("content fetched %d times, want 1 (cached)", hits.Load())
	}
	c.now = func() time.Time { return now.Add(contentTTL + time.Second) }
	c.Strategy(ctx, "long-call", "en")
	if hits.Load() != 2 {
		t.Fatal("cache never expires")
	}
	for range 2 {
		if q, err := c.Quote(ctx, "deribit", "BTC-1JAN30-100000-C"); err != nil || q.Ask != 2 {
			t.Fatalf("quote: %+v %v", q, err)
		}
	}
	if hits.Load() != 4 {
		t.Fatalf("quote served from cache (%d hits)", hits.Load())
	}
}

func TestErrors(t *testing.T) {
	c, _ := serve(t, nil)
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
