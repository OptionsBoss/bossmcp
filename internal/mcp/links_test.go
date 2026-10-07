package mcp

import (
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestPageURLs(t *testing.T) {
	now := time.Now()
	qs, exp := chainQuotes(now)
	src := newSite(t, qs)
	cs := connectWith(t, Config{Version: "test", Lang: "pt", Site: src})
	base := src.URL()
	date := exp.UTC().Format("2006-01-02")

	link := func(args map[string]any) string {
		t.Helper()
		var out pageURLOut
		call(t, cs, "trumae_page_url", args, &out)
		return out.URL
	}

	// A strategy page opened on a venue, expiry and strike, in the
	// daemon's language: exactly the query the strategy page reads.
	u, err := url.Parse(link(map[string]any{"page": "strategy", "slug": "short-iron-condor",
		"exchange": "deribit", "currency": "btc", "expiry": date, "strike": 100000, "width": 2}))
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	if u.Path != "/pt/strategy/short-iron-condor" || q.Get("exchange") != "deribit" || q.Get("currency") != "BTC" ||
		q.Get("expiry") != strconv.FormatInt(exp.Unix(), 10) || q.Get("strike") != "100000" || q.Get("width") != "2" {
		t.Fatalf("strategy url = %s", u)
	}
	if got := link(map[string]any{"page": "strategy", "slug": "long-call", "lang": "en"}); got != base+"/strategy/long-call" {
		t.Fatalf("english strategy url = %s", got)
	}
	if got := link(map[string]any{"page": "scanner", "exchange": "deribit", "currency": "BTC", "direction": "neutral", "max_dte": 30, "sort": "pop"}); !strings.HasPrefix(got, base+"/pt/scanner?") ||
		!strings.Contains(got, "direction=neutral") || !strings.Contains(got, "max_dte=30") || !strings.Contains(got, "desc=1") {
		t.Fatalf("scanner url = %s", got)
	}
	if got := link(map[string]any{"page": "learn", "slug": "vega"}); got != base+"/pt/learn/greeks/vega" {
		t.Fatalf("learn url = %s", got)
	}
	if got := link(map[string]any{"page": "search", "query": "borboleta"}); got != base+"/pt/search?q=borboleta" {
		t.Fatalf("search url = %s", got)
	}

	// Never a link to a page that would 404 or ignore its parameters.
	if code := callErr(t, cs, "trumae_page_url", map[string]any{"page": "strategy", "slug": "nope"}); code != CodeNotFound {
		t.Errorf("unknown slug: %q", code)
	}
	if code := callErr(t, cs, "trumae_page_url", map[string]any{"page": "strategy", "slug": "long-call", "exchange": "deribit", "currency": "BTC", "expiry": "1999-01-01"}); code != CodeNotFound {
		t.Errorf("unknown expiry: %q", code)
	}
	if code := callErr(t, cs, "trumae_page_url", map[string]any{"page": "strategy", "slug": "long-call", "strike": 100000}); code != CodeInvalidArgument {
		t.Errorf("strike without expiry: %q", code)
	}
	callInvalid(t, cs, "trumae_page_url", map[string]any{"page": "casino"})
}

// Content answers carry the page URL in the language asked for.
func TestContentCarriesURLs(t *testing.T) {
	src := newSite(t, nil)
	cs := connectWith(t, Config{Version: "test", Lang: "en", Site: src})
	var st strategyOut
	call(t, cs, "trumae_get_strategy", map[string]any{"slug": "long-call", "lang": "es"}, &st)
	if st.URL != src.URL()+"/es/strategy/long-call" {
		t.Fatalf("strategy url = %q", st.URL)
	}
	var g glossaryOut
	call(t, cs, "trumae_get_glossary", map[string]any{"term": "delta"}, &g)
	if g.URL != src.URL()+"/learn/greeks/delta" {
		t.Fatalf("glossary url = %q", g.URL)
	}
	var sr searchOut
	call(t, cs, "trumae_search", map[string]any{"query": "delta"}, &sr)
	for _, r := range sr.Results {
		if r.URL == "" || !strings.HasPrefix(r.URL, src.URL()+"/") {
			t.Fatalf("search result without url: %+v", r)
		}
	}
}
