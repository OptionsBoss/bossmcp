// Package fakesite is a stand-in for the BOSS site's /api/v1 in tests --
// the real one is trumae.tech's private code, so BOSSMCP's tests can't
// run it in process.
//
// Content endpoints (strategies, articles, concepts, glossary, search)
// serve responses recorded from the real API, one file per request in
// testdata/content. They're the site's actual text, not fixtures written
// to match the tests. To record a missing one, run the tests with
// BOSSMCP_FAKESITE_RECORD set to a running BOSS site (its base URL): a
// request with no recording is then fetched there, saved and served.
//
// Market endpoints (markets, expiries, chain, quote) are computed from
// the Quotes a test sets, so tests can build exactly the book they need.
// Scan and paper return what a test puts in Scan, Analysis and Adjust:
// what BOSSMCP does with the site's answers is under test here; the
// site's own math is tested in the site's repository.
package fakesite

import (
	"cmp"
	"crypto/sha1"
	"embed"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	api "github.com/OptionsBoss/boss-api"
)

//go:embed testdata/content
var recorded embed.FS

type recording struct {
	Key    string          `json:"key"`
	Status int             `json:"status"`
	Body   json.RawMessage `json:"body"`
}

// Site is one fake BOSS site. Set its fields before or between requests.
type Site struct {
	Quotes   []api.Quote
	Scan     api.ScanResult
	Analysis api.PaperAnalysis
	Adjust   api.PaperAdjustments

	// Pass, when set, is the one pass /api/v2 accepts, as Plan (default
	// pro_mcp); premium endpoints and /api/v2/pass then need it, and the
	// rest is served either way, as the real site does. Checkout is what
	// its 402s point to.
	Pass, Plan, Checkout string
	// NoV2 makes the site an old deploy: /api/v2 answers the site's HTML
	// 404, as before v2 existed.
	NoV2 bool

	t        testing.TB
	srv      *httptest.Server
	mu       sync.Mutex
	requests []*url.URL
	// auth is each request's Authorization header, by request.
	auth []string
}

// New starts a fake site for the test's lifetime.
func New(t testing.TB) *Site {
	t.Helper()
	s := &Site{t: t}
	s.srv = httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *Site) URL() string { return s.srv.URL }

// Requests returns the query of every request made to path, oldest first.
// A v2 request counts under its v1 path ("/api/v1/scan"): the versions
// serve the same thing.
func (s *Site) Requests(path string) []url.Values {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []url.Values
	for _, u := range s.requests {
		if u.Path == path {
			out = append(out, u.Query())
		}
	}
	return out
}

// Auths returns the Authorization header of every v2 request, oldest
// first ("" when none was sent).
func (s *Site) Auths() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.auth...)
}

func (s *Site) serve(w http.ResponseWriter, r *http.Request) {
	v2 := strings.HasPrefix(r.URL.Path, api.PrefixV2)
	if v2 && s.NoV2 {
		w.Header().Set("Content-Type", "text/html")
		w.WriteHeader(404)
		w.Write([]byte("<!doctype html><title>Not found</title>"))
		return
	}
	if v2 {
		// Served as the v1 path from here on, recordings included.
		u := *r.URL
		u.Path = api.Prefix + strings.TrimPrefix(r.URL.Path, api.PrefixV2)
		if r.URL.RawPath != "" {
			u.RawPath = api.Prefix + strings.TrimPrefix(r.URL.RawPath, api.PrefixV2)
		}
		r = r.Clone(r.Context())
		r.URL = &u
	}
	s.mu.Lock()
	s.requests = append(s.requests, r.URL)
	if v2 {
		s.auth = append(s.auth, r.Header.Get("Authorization"))
	}
	s.mu.Unlock()
	q := r.URL.Query()
	path := strings.TrimPrefix(r.URL.Path, api.Prefix)
	if v2 && !s.passGate(w, r, path) {
		return
	}
	if l := q.Get("lang"); l != "" && !slices.Contains(api.Langs, l) {
		writeJSON(w, 400, api.Error{Code: api.CodeInvalidArgument, Message: "unsupported lang"})
		return
	}
	switch path {
	case "markets":
		writeJSON(w, 200, s.markets())
	case "expiries":
		s.expiries(w, q.Get("exchange"), q.Get("currency"))
	case "chain":
		s.chain(w, q.Get("exchange"), q.Get("currency"), q.Get("expiry"))
	case "quote":
		if quote, ok := s.find(q.Get("exchange"), q.Get("instrument")); ok {
			writeJSON(w, 200, quote)
			return
		}
		writeJSON(w, 404, api.Error{Code: api.CodeNotFound, Message: "no live quote"})
	case "scan":
		res := s.Scan
		if n := atoi(q.Get("limit")); n > 0 && n < len(res.Candidates) {
			res.Candidates = res.Candidates[:n]
		}
		writeJSON(w, 200, res)
	case "paper/analyze":
		s.paperAnalyze(w, q)
	case "paper/adjust":
		if q.Get("p") == "" {
			writeJSON(w, 400, api.Error{Code: api.CodeInvalidArgument, Message: "p is required"})
			return
		}
		res := s.Adjust
		res.Mode = cmp.Or(q.Get("mode"), "adjust")
		if n := atoi(q.Get("limit")); n > 0 && n < len(res.Candidates) {
			res.Candidates = res.Candidates[:n]
		}
		writeJSON(w, 200, res)
	default:
		s.content(w, r)
	}
}

func (s *Site) paperAnalyze(w http.ResponseWriter, q url.Values) {
	a := s.Analysis
	if p := q.Get("p"); p != "" {
		a.Position = json.RawMessage(p)
		writeJSON(w, 200, a)
		return
	}
	var legs []api.PaperLegInput
	if json.Unmarshal([]byte(q.Get("legs")), &legs) != nil || len(legs) == 0 || q.Get("exchange") == "" || q.Get("currency") == "" {
		writeJSON(w, 400, api.Error{Code: api.CodeInvalidArgument, Message: "give p, or exchange, currency and legs"})
		return
	}
	for _, l := range legs {
		if _, ok := s.find(q.Get("exchange"), l.Instrument); !ok {
			writeJSON(w, 404, api.Error{Code: api.CodeNotFound, Message: "no live quote for " + l.Instrument})
			return
		}
	}
	// A position the way the site writes one: enough to round-trip.
	pos, _ := json.Marshal(map[string]any{"x": q.Get("exchange"), "c": q.Get("currency"), "q": 1, "l": legs})
	a.Position, a.Exchange, a.Currency = pos, q.Get("exchange"), q.Get("currency")
	writeJSON(w, 200, a)
}

func (s *Site) find(exchange, instrument string) (api.Quote, bool) {
	for _, q := range s.Quotes {
		if q.Exchange == exchange && q.Instrument == instrument {
			return q, true
		}
	}
	return api.Quote{}, false
}

func (s *Site) markets() api.MarketList {
	out := api.MarketList{Markets: []api.Market{}}
	by := map[string][]string{}
	var order []string
	for _, q := range s.Quotes {
		if _, ok := by[q.Exchange]; !ok {
			order = append(order, q.Exchange)
		}
		if !slices.Contains(by[q.Exchange], q.Currency) {
			by[q.Exchange] = append(by[q.Exchange], q.Currency)
		}
	}
	for _, ex := range order {
		out.Markets = append(out.Markets, api.Market{Exchange: ex, Currencies: by[ex]})
	}
	return out
}

func date(t time.Time) string { return t.UTC().Format("2006-01-02") }

func (s *Site) expiries(w http.ResponseWriter, exchange, currency string) {
	out := api.ExpiryList{Exchange: exchange, Currency: currency, Expiries: []api.Expiry{}}
	byDate := map[string]*api.Expiry{}
	strikes := map[string]map[float64]bool{}
	for _, q := range s.Quotes {
		if q.Exchange != exchange || q.Currency != currency {
			continue
		}
		out.IndexUSD = q.IndexPrice
		d := date(q.Expiry)
		if byDate[d] == nil {
			byDate[d] = &api.Expiry{Expiry: q.Expiry, Date: d, DaysToExpiry: time.Until(q.Expiry).Hours() / 24, ForwardUSD: q.Underlying}
			strikes[d] = map[float64]bool{}
		}
		strikes[d][q.Strike] = true
	}
	if len(byDate) == 0 {
		writeJSON(w, 404, api.Error{Code: api.CodeNotFound, Message: "no live options"})
		return
	}
	for d, e := range byDate {
		e.Strikes = len(strikes[d])
		out.Expiries = append(out.Expiries, *e)
	}
	slices.SortFunc(out.Expiries, func(a, b api.Expiry) int { return a.Expiry.Compare(b.Expiry) })
	writeJSON(w, 200, out)
}

func (s *Site) chain(w http.ResponseWriter, exchange, currency, d string) {
	out := api.Chain{Exchange: exchange, Currency: currency, Date: d, Rows: []api.ChainRow{}}
	rows := map[float64]*api.ChainRow{}
	for _, q := range s.Quotes {
		if q.Exchange != exchange || q.Currency != currency || date(q.Expiry) != d {
			continue
		}
		out.Expiry, out.ForwardUSD, out.IndexUSD = q.Expiry, q.Underlying, q.IndexPrice
		if rows[q.Strike] == nil {
			rows[q.Strike] = &api.ChainRow{Strike: q.Strike}
		}
		q := q
		if q.Right == "put" {
			rows[q.Strike].Put = &q
		} else {
			rows[q.Strike].Call = &q
		}
	}
	if len(rows) == 0 {
		writeJSON(w, 404, api.Error{Code: api.CodeNotFound, Message: "no options expire on " + d})
		return
	}
	for _, r := range rows {
		out.Rows = append(out.Rows, *r)
	}
	slices.SortFunc(out.Rows, func(a, b api.ChainRow) int { return cmp.Compare(a.Strike, b.Strike) })
	writeJSON(w, 200, out)
}

// content serves a recorded response, recording it first if asked to.
// The key is the path as sent, still escaped: a glossary term like
// "Capped / Uncapped" travels as %2F, and decoding it would both change
// the key and break the real site's {term} route when recording.
// passGate plays /api/v2's pass rules when Pass is set; it reports
// whether the request goes on to the endpoint.
func (s *Site) passGate(w http.ResponseWriter, r *http.Request, path string) bool {
	if s.Pass == "" {
		if path == "pass" {
			writeJSON(w, 402, api.Error{Code: api.CodePassRequired, Message: "send a pass", Checkout: s.Checkout})
			return false
		}
		return true
	}
	plan := cmp.Or(s.Plan, api.PlanProMCP)
	auth := r.Header.Get("Authorization")
	sent := auth != ""
	valid := auth == "Bearer "+s.Pass
	switch {
	case sent && !valid:
		writeJSON(w, 401, api.Error{Code: api.CodePassInvalid, Message: "not a pass this site accepts"})
		return false
	case path == "pass" && !sent:
		writeJSON(w, 402, api.Error{Code: api.CodePassRequired, Message: "send a pass", Checkout: s.Checkout})
		return false
	case path == "pass":
		writeJSON(w, 200, api.PassStatus{Plan: plan, Expires: time.Now().AddDate(0, 1, 0).UTC(), QuotaLimit: 20000, QuotaUsed: 1})
		return false
	case api.ClassOf(path) == api.ClassPremium && !sent:
		writeJSON(w, 402, api.Error{Code: api.CodePassRequired, Message: "/" + path + " needs a BOSS Pro + MCP pass", Checkout: s.Checkout})
		return false
	case api.ClassOf(path) == api.ClassPremium && plan != api.PlanProMCP:
		writeJSON(w, 403, api.Error{Code: api.CodePlanRequired, Message: "needs Pro + MCP", Checkout: s.Checkout})
		return false
	}
	return true
}

func (s *Site) content(w http.ResponseWriter, r *http.Request) {
	key := r.URL.EscapedPath()
	if q := r.URL.Query().Encode(); q != "" {
		key += "?" + q
	}
	name := "testdata/content/" + fileFor(key)
	if b, err := recorded.ReadFile(name); err == nil {
		replay(w, b)
		return
	}
	upstream := os.Getenv("BOSSMCP_FAKESITE_RECORD")
	if upstream == "" {
		s.t.Logf("fakesite: no recording for %s; run with BOSSMCP_FAKESITE_RECORD=<site url> to record it", key)
		writeJSON(w, 404, api.Error{Code: api.CodeNotFound, Message: "fakesite: no recording for " + key})
		return
	}
	resp, err := http.Get(strings.TrimRight(upstream, "/") + key)
	if err != nil {
		s.t.Errorf("fakesite: recording %s: %v", key, err)
		writeJSON(w, 502, api.Error{Code: "internal", Message: err.Error()})
		return
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	rec, _ := json.MarshalIndent(recording{Key: key, Status: resp.StatusCode, Body: body}, "", " ")
	_, here, _, _ := runtime.Caller(0)
	if err := os.WriteFile(filepath.Join(filepath.Dir(here), name), rec, 0o644); err != nil {
		s.t.Errorf("fakesite: saving %s: %v", key, err)
	}
	replay(w, rec)
}

func replay(w http.ResponseWriter, b []byte) {
	var rec recording
	if json.Unmarshal(b, &rec) != nil {
		writeJSON(w, 500, api.Error{Code: "internal", Message: "bad recording"})
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(rec.Status)
	w.Write(rec.Body)
}

// fileFor names a recording after its request, readable enough to find
// by eye and unique by hash.
func fileFor(key string) string {
	h := sha1.Sum([]byte(key))
	slug := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' {
			return r
		}
		return '_'
	}, strings.ToLower(strings.TrimPrefix(key, api.Prefix)))
	if len(slug) > 60 {
		slug = slug[:60]
	}
	return slug + "-" + hex.EncodeToString(h[:4]) + ".json"
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func atoi(s string) int {
	n := 0
	for _, c := range s {
		if c < '0' || c > '9' {
			return 0
		}
		n = n*10 + int(c-'0')
	}
	return n
}
