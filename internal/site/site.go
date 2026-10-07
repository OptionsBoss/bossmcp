// Package site is BOSSMCP's client for BOSS's read-only JSON API
// (/api/v1 on trumae.tech, internal/api): every strategy text, article,
// glossary entry and the quote behind an order preview come from the
// published site, so BOSSMCP always answers with what the site says now
// and needs no Redis, no ingest and no content compiled in.
package site

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/trumae/goboss/internal/api"
)

// DefaultURL is where the published site lives. It is BOSSMCP's default
// for -site-url, a client setting -- BOSS itself still never hardcodes its
// own domain (CLAUDE.md); a self-hosted or local cmd/boss works the same.
const DefaultURL = "https://trumae.tech"

// Unavailable means the site couldn't be reached or answered garbage --
// as opposed to a *api.Error, which is the site answering "no".
type Unavailable struct{ Err error }

func (e *Unavailable) Error() string { return "BOSS site unavailable: " + e.Err.Error() }
func (e *Unavailable) Unwrap() error { return e.Err }

// contentTTL matches the API's own Cache-Control: content changes only
// with a deploy, so a few minutes of reuse costs nothing and spares a
// round trip per tool call.
const contentTTL = 5 * time.Minute

type Client struct {
	base string
	http *http.Client
	now  func() time.Time

	mu    sync.Mutex
	cache map[string]cached
}

type cached struct {
	body    []byte
	expires time.Time
}

func New(base string) *Client {
	return &Client{
		base:  strings.TrimRight(base, "/"),
		http:  &http.Client{Timeout: 10 * time.Second},
		now:   time.Now,
		cache: map[string]cached{},
	}
}

func (c *Client) get(ctx context.Context, path string, q url.Values, out any, cache bool) error {
	u := c.base + api.Prefix + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	if cache {
		c.mu.Lock()
		hit, ok := c.cache[u]
		c.mu.Unlock()
		if ok && c.now().Before(hit.expires) {
			return json.Unmarshal(hit.body, out)
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "bossmcp")
	resp, err := c.http.Do(req)
	if err != nil {
		return &Unavailable{Err: err}
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return &Unavailable{Err: err}
	}
	if resp.StatusCode != http.StatusOK {
		var e api.Error
		if json.Unmarshal(body, &e) == nil && e.Code != "" && resp.StatusCode < 500 {
			return &e
		}
		if resp.StatusCode == http.StatusNotFound {
			// The site's styled HTML 404, not the API's JSON one: this
			// deploy predates /api/v1.
			return &Unavailable{Err: fmt.Errorf("%s has no %s API (site deployed before it existed?)", c.base, api.Prefix)}
		}
		return &Unavailable{Err: fmt.Errorf("%s: HTTP %s", path, resp.Status)}
	}
	if err := json.Unmarshal(body, out); err != nil {
		// A 200 that isn't the API's JSON: a captive portal, a proxy, an
		// old site build without /api/v1.
		return &Unavailable{Err: fmt.Errorf("%s: unexpected response", path)}
	}
	if cache {
		c.mu.Lock()
		c.cache[u] = cached{body: body, expires: c.now().Add(contentTTL)}
		c.mu.Unlock()
	}
	return nil
}

func langQ(lang string, extra ...string) url.Values {
	q := url.Values{"lang": {lang}}
	for i := 0; i+1 < len(extra); i += 2 {
		q.Set(extra[i], extra[i+1])
	}
	return q
}

func (c *Client) Strategies(ctx context.Context, lang string) ([]api.StrategySummary, error) {
	var out api.StrategyList
	err := c.get(ctx, "strategies", langQ(lang), &out, true)
	return out.Strategies, err
}

func (c *Client) Strategy(ctx context.Context, slug string, lang string) (api.Strategy, error) {
	var out api.Strategy
	err := c.get(ctx, "strategies/"+url.PathEscape(slug), langQ(lang), &out, true)
	return out, err
}

func (c *Client) Articles(ctx context.Context, lang string) ([]api.ArticleSummary, error) {
	var out api.ArticleList
	err := c.get(ctx, "articles", langQ(lang), &out, true)
	return out.Articles, err
}

// Article takes a concept key ("vega") or an article key ("greeks/vega").
func (c *Client) Article(ctx context.Context, key string, lang string) (api.Article, error) {
	var out api.Article
	path := "concepts/" + url.PathEscape(key)
	if group, slug, ok := strings.Cut(key, "/"); ok {
		path = "articles/" + url.PathEscape(group) + "/" + url.PathEscape(slug)
	}
	err := c.get(ctx, path, langQ(lang), &out, true)
	return out, err
}

func (c *Client) Glossary(ctx context.Context, term string, lang string) (api.GlossaryEntry, error) {
	var out api.GlossaryEntry
	err := c.get(ctx, "glossary/"+url.PathEscape(term), langQ(lang), &out, true)
	return out, err
}

func (c *Client) Search(ctx context.Context, query string, lang string) ([]api.SearchResult, error) {
	var out api.SearchResults
	err := c.get(ctx, "search", langQ(lang, "q", query), &out, true)
	return out.Results, err
}

// Quote is the live book for one instrument, never cached. Only the
// exchange and instrument name go to the site -- never the side, size or
// account of the order being previewed.
func (c *Client) Quote(ctx context.Context, exchange, instrument string) (api.Quote, error) {
	var out api.Quote
	err := c.get(ctx, "quote", url.Values{"exchange": {exchange}, "instrument": {instrument}}, &out, false)
	return out, err
}

// IsNotFound reports whether err is the site saying the thing doesn't exist.
func IsNotFound(err error) bool {
	var e *api.Error
	return errors.As(err, &e) && e.Code == api.CodeNotFound
}

// Markets, Expiries and Chain are the live market structure an agent
// needs to name an instrument; like Quote, never cached.
func (c *Client) Markets(ctx context.Context) ([]api.Market, error) {
	var out api.MarketList
	err := c.get(ctx, "markets", nil, &out, false)
	return out.Markets, err
}

func (c *Client) Expiries(ctx context.Context, exchange, currency string) (api.ExpiryList, error) {
	var out api.ExpiryList
	err := c.get(ctx, "expiries", url.Values{"exchange": {exchange}, "currency": {currency}}, &out, false)
	return out, err
}

func (c *Client) Chain(ctx context.Context, exchange, currency, date string) (api.Chain, error) {
	var out api.Chain
	err := c.get(ctx, "chain", url.Values{"exchange": {exchange}, "currency": {currency}, "expiry": {date}}, &out, false)
	return out, err
}

// URL is the site this client reads.
func (c *Client) URL() string { return c.base }
