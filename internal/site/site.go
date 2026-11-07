// Package site is BOSSMCP's client for BOSS's read-only JSON API
// (/api/v2 on trumae.tech, with the user's BOSS pass when one is set;
// /api/v1 on a site that predates v2): every strategy text, article,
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
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	api "github.com/OptionsBoss/boss-api"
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
	// pass returns the user's BOSS pass ("" for none); nil, none.
	pass func() string
	// legacy is set once the site turns out to have no /api/v2 (a
	// deploy older than it): from then on every call uses /api/v1,
	// without a pass, as BOSSMCP did before passes existed.
	legacy atomic.Bool

	mu       sync.Mutex
	cache    map[string]cached
	checkout string
}

// SetPassSource sets where the client gets the pass it sends to
// /api/v2. It is asked on every call, so a pass set or removed while the
// daemon runs takes effect without a restart.
func (c *Client) SetPassSource(f func() string) { c.pass = f }

func (c *Client) currentPass() string {
	if c.pass == nil {
		return ""
	}
	return c.pass()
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
	return c.getWith(ctx, path, q, out, cache, c.currentPass())
}

// getWith is one API call sending token (none if empty). Content is
// cached by URL alone: it is the same with or without a pass, and a
// cache hit costs no quota.
func (c *Client) getWith(ctx context.Context, path string, q url.Values, out any, cache bool, token string) error {
	legacy := c.legacy.Load()
	prefix := api.PrefixV2
	if legacy {
		prefix = api.Prefix
	}
	u := c.base + prefix + path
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
	if token != "" && !legacy {
		req.Header.Set("Authorization", "Bearer "+token)
	}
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
			// deploy predates the version asked for. No v2: fall back
			// to v1 for good (passes don't exist there); no v1 either:
			// nothing to talk to.
			if !legacy && path != "pass" {
				c.legacy.Store(true)
				return c.getWith(ctx, path, q, out, cache, token)
			}
			return &Unavailable{Err: fmt.Errorf("%s has no %s API (site deployed before it existed?)", c.base, prefix)}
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

// ErrNoV2 means the site predates /api/v2, so it knows no pass.
var ErrNoV2 = errors.New("this BOSS site predates /api/v2 and BOSS passes")

// PassStatus asks the site what token is (the configured pass if token
// is empty) and how much of today's quota it has used. Without a pass
// the site answers pass_required, as an *api.Error.
func (c *Client) PassStatus(ctx context.Context, token string) (api.PassStatus, error) {
	if c.legacy.Load() {
		return api.PassStatus{}, ErrNoV2
	}
	if token == "" {
		token = c.currentPass()
	}
	var out api.PassStatus
	err := c.getWith(ctx, "pass", nil, &out, false, token)
	var u *Unavailable
	if errors.As(err, &u) && strings.Contains(u.Error(), "has no "+api.PrefixV2) {
		return out, ErrNoV2
	}
	return out, err
}

// Checkout is where the site sells passes, from its own pass_required
// answer (BOSSMCP doesn't hardcode it); "" if the site doesn't say.
func (c *Client) Checkout(ctx context.Context) string {
	c.mu.Lock()
	if c.checkout != "" {
		defer c.mu.Unlock()
		return c.checkout
	}
	c.mu.Unlock()
	if c.legacy.Load() {
		return ""
	}
	// Asked without a pass on purpose: that answer always names it.
	var st api.PassStatus
	err := c.getWith(ctx, "pass", nil, &st, false, "")
	var ce *api.Error
	if errors.As(err, &ce) && ce.Checkout != "" {
		c.mu.Lock()
		c.checkout = ce.Checkout
		c.mu.Unlock()
		return ce.Checkout
	}
	return ""
}

// PaperInput is the position a paper call prices: Position (the site's
// paper format, from an earlier analysis) or Legs to price as if opened
// now. Never cached: it's live pricing, and the site keeps nothing.
type PaperInput struct {
	Position    json.RawMessage
	Exchange    string
	Currency    string
	Legs        []api.PaperLegInput
	Qty         float64
	Collateral  float64
	MarginModel string
	Lang        string
}

func (in PaperInput) query() url.Values {
	q := url.Values{}
	if in.Lang != "" {
		q.Set("lang", in.Lang)
	}
	if len(in.Position) > 0 {
		q.Set("p", string(in.Position))
		return q
	}
	legs, _ := json.Marshal(in.Legs)
	q.Set("exchange", in.Exchange)
	q.Set("currency", in.Currency)
	q.Set("legs", string(legs))
	if in.Qty > 0 {
		q.Set("qty", strconv.FormatFloat(in.Qty, 'f', -1, 64))
	}
	if in.Collateral > 0 {
		q.Set("collateral", strconv.FormatFloat(in.Collateral, 'f', -1, 64))
		q.Set("margin_model", in.MarginModel)
	}
	return q
}

// PaperAnalyze is the site's paper trading analysis of one position.
func (c *Client) PaperAnalyze(ctx context.Context, in PaperInput) (api.PaperAnalysis, error) {
	var out api.PaperAnalysis
	err := c.get(ctx, "paper/analyze", in.query(), &out, false)
	return out, err
}

// PaperAdjust is the site's roll (mode "roll") or adjust panel for one
// position, as data. slug names the strategy the position is, when known.
func (c *Client) PaperAdjust(ctx context.Context, in PaperInput, mode, slug string, limit int) (api.PaperAdjustments, error) {
	q := in.query()
	q.Set("mode", mode)
	if slug != "" {
		q.Set("slug", slug)
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	var out api.PaperAdjustments
	err := c.get(ctx, "paper/adjust", q, &out, false)
	return out, err
}

// Scan is the site's scanner (/api/v1/scan) with the scanner page's own
// filter parameters. Never cached here: the site already shares one
// background-refreshed computation among every caller.
func (c *Client) Scan(ctx context.Context, filters url.Values) (api.ScanResult, error) {
	var out api.ScanResult
	err := c.get(ctx, "scan", filters, &out, false)
	return out, err
}
