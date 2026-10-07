package mcp

import (
	"context"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/trumae/goboss/internal/api"

	"github.com/trumae/goboss/bossmcp/internal/secrets"
	"github.com/trumae/goboss/bossmcp/internal/site"
)

// market_scan is BOSS's scanner for the agent: every scanner-eligible
// strategy built at live prices across venues, underlyings and expiries,
// scored after execution costs and ranked -- the /scanner page's own
// computation and filters. Each candidate comes with its legs by
// instrument (ready for paper_analyze), and links to the strategy page
// set to it and to the scanner with the same filters.

type scanIn struct {
	Venue       string `json:"venue,omitempty"`
	Currency    string `json:"currency,omitempty" jsonschema:"underlying, e.g. BTC"`
	Direction   string `json:"direction,omitempty"`
	Proficiency string `json:"proficiency,omitempty" jsonschema:"the most advanced strategies to include, by BOSS's skill levels"`
	Strategy    string `json:"strategy,omitempty" jsonschema:"only this strategy slug"`
	MinDTE      int    `json:"min_dte,omitempty" jsonschema:"minimum days to expiry (the site's default when omitted)"`
	MaxDTE      int    `json:"max_dte,omitempty" jsonschema:"maximum days to expiry"`
	Sort        string `json:"sort,omitempty" jsonschema:"ranking: pop (probability of profit, default), rewardRisk, maxProfit, maxLoss, credit, dte, iv, delta, strategy"`
	Ascending   bool   `json:"ascending,omitempty" jsonschema:"sort ascending instead of the default descending"`
	Limit       int    `json:"limit,omitempty" jsonschema:"how many candidates, 1-20; default 10"`
	Lang        string `json:"lang,omitempty"`
}

type scanCandidateOut struct {
	api.ScanCandidate
	URL string `json:"url" jsonschema:"the strategy page on the BOSS site set to exactly this candidate (venue, expiry, strike, shape): live payoff, Greeks, costs"`
}

type scanOut struct {
	Candidates []scanCandidateOut `json:"candidates"`
	Total      int                `json:"total" jsonschema:"candidates matching the filters before the limit"`
	AgeSeconds float64            `json:"age_seconds" jsonschema:"how long ago the site computed this ranking (it refreshes every ~30 s)"`
	ScannerURL string             `json:"scanner_url" jsonschema:"the scanner page on the BOSS site with these filters"`
	Note       string             `json:"note"`
}

const scanNote = "Ranked by BOSS's scanner on mainnet market data, after execution costs (ask to buy, bid to sell, fees). A ranking is not advice: check a candidate with paper_analyze and the user before any order."

func addScanTool(s *sdk.Server, src *site.Client, defLang string, env *toolEnv) {
	l := newLinks(src)
	addTool(s, env, &sdk.Tool{Name: "market_scan", Annotations: &sdk.ToolAnnotations{ReadOnlyHint: true},
		InputSchema: schemaFor[scanIn](edits{
			"venue": oneOf(secrets.Venues...), "lang": oneOf(api.Langs...),
			"direction":   oneOf("bullish", "bearish", "neutral"),
			"proficiency": oneOf("novice", "intermediate", "advanced", "expert"),
			"sort":        oneOf("pop", "rewardRisk", "maxProfit", "maxLoss", "credit", "dte", "iv", "delta", "strategy"),
			"limit": func(s *jsonschema.Schema) {
				lo, hi := 1.0, 20.0
				s.Minimum, s.Maximum = &lo, &hi
			},
			"min_dte": func(s *jsonschema.Schema) { zero := 0.0; s.Minimum = &zero },
			"max_dte": func(s *jsonschema.Schema) { zero := 0.0; s.Minimum = &zero },
		}),
		Description: "Find option structures with BOSS's scanner: every strategy it scans, built at live prices across venues, underlyings and expiries, scored after execution costs (net cost or credit, max profit/loss, reward/risk, probability of profit, delta) and ranked. Filter by venue, underlying, market view (direction), proficiency, strategy and days to expiry. Each candidate has its legs by instrument, ready for paper_analyze, and a url to its strategy page. " + scanNote},
		func(ctx context.Context, _ *sdk.CallToolRequest, in scanIn) (*sdk.CallToolResult, scanOut, error) {
			lang, err := resolveLang(in.Lang, defLang)
			if err != nil {
				return nil, scanOut{}, err
			}
			q := url.Values{"lang": {lang}}
			set := func(k, v string) {
				if v != "" {
					q.Set(k, v)
				}
			}
			set("exchange", in.Venue)
			set("currency", strings.ToUpper(in.Currency))
			set("direction", in.Direction)
			set("proficiency", in.Proficiency)
			set("strategy", in.Strategy)
			if in.MinDTE > 0 {
				q.Set("min_dte", strconv.Itoa(in.MinDTE))
			}
			if in.MaxDTE > 0 {
				q.Set("max_dte", strconv.Itoa(in.MaxDTE))
			}
			if in.Sort != "" {
				q.Set("sort", in.Sort)
				if !in.Ascending {
					q.Set("desc", "1")
				}
			}
			limit := in.Limit
			if limit == 0 {
				limit = 10
			}
			q.Set("limit", strconv.Itoa(limit))

			res, err := src.Scan(ctx, q)
			if err != nil {
				return nil, scanOut{}, siteErr(err)
			}
			out := scanOut{
				Candidates: make([]scanCandidateOut, len(res.Candidates)), Total: res.Total, Note: scanNote,
				ScannerURL: l.pagePathQuery(lang, res.ScannerPath),
			}
			if !res.ComputedAt.IsZero() {
				out.AgeSeconds = float64(int(time.Since(res.ComputedAt).Seconds()))
			}
			for i, c := range res.Candidates {
				out.Candidates[i] = scanCandidateOut{c, l.pagePathQuery(lang, c.Path)}
			}
			return nil, out, nil
		})
}

// pagePathQuery is page for a language-less path that may already carry
// its query string (what the site's API hands back).
func (l links) pagePathQuery(lang, pathQuery string) string {
	path, rawQuery, _ := strings.Cut(pathQuery, "?")
	q, _ := url.ParseQuery(rawQuery)
	return l.page(lang, path, q)
}
