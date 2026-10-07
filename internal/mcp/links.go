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

// Links into the published site. Text can only say so much; the site
// shows the live payoff, Greeks, scanner and paper trading, so whenever a
// user would understand more by looking, the agent hands them a URL that
// lands on the right page already set up -- language, venue, expiry,
// strike. The URLs follow the site's own conventions (CLAUDE.md):
// language as a path prefix (English bare, /es, /pt), expiries as Unix
// seconds, and the query parameters each page's handler reads.

type links struct{ base string }

func newLinks(src *site.Client) links {
	if src == nil {
		return links{}
	}
	return links{base: src.URL()}
}

func (l links) page(lang, path string, q url.Values) string {
	if l.base == "" {
		return ""
	}
	prefix := ""
	if lang != "" && lang != "en" {
		prefix = "/" + lang
	}
	u := l.base + prefix + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	return u
}

func unix(t time.Time) string { return strconv.FormatInt(t.Unix(), 10) }

// pageURLIn describes one page; which fields apply depends on Page.
type pageURLIn struct {
	Page        string  `json:"page" jsonschema:"strategy: a strategy's live page (payoff, Greeks, legs, costs); scanner: ranked live structures; dashboard: a venue/underlying's market overview; market: all underlyings at a glance; compare_venues: the same contract across venues; paper: paper trading; learn: a knowledge-base article; glossary: the A-Z glossary; search: site search"`
	Lang        string  `json:"lang,omitempty"`
	Slug        string  `json:"slug,omitempty" jsonschema:"strategy slug (page=strategy, or scanner's strategy filter), or article/concept key (page=learn)"`
	Exchange    string  `json:"exchange,omitempty" jsonschema:"venue (strategy, scanner, dashboard)"`
	Currency    string  `json:"currency,omitempty" jsonschema:"underlying, e.g. BTC (strategy, scanner, dashboard)"`
	Expiry      string  `json:"expiry,omitempty" jsonschema:"YYYY-MM-DD from market_list_expiries (strategy, dashboard)"`
	FarExpiry   string  `json:"far_expiry,omitempty" jsonschema:"YYYY-MM-DD, calendars and diagonals only"`
	Strike      float64 `json:"strike,omitempty" jsonschema:"the structure's anchor strike on that expiry's ladder (strategy; needs expiry)"`
	Width       int     `json:"width,omitempty" jsonschema:"strikes between body legs (strategy)"`
	WingWidth   int     `json:"wing_width,omitempty" jsonschema:"extra strikes to the wings (strategy)"`
	Ratio       int     `json:"ratio,omitempty" jsonschema:"ratio of ratio spreads/backspreads (strategy)"`
	Direction   string  `json:"direction,omitempty" jsonschema:"scanner filter"`
	Proficiency string  `json:"proficiency,omitempty" jsonschema:"scanner filter"`
	MinDTE      int     `json:"min_dte,omitempty" jsonschema:"scanner filter: minimum days to expiry"`
	MaxDTE      int     `json:"max_dte,omitempty" jsonschema:"scanner filter: maximum days to expiry"`
	Sort        string  `json:"sort,omitempty" jsonschema:"scanner order; descending"`
	Query       string  `json:"query,omitempty" jsonschema:"search text (page=search)"`
}

type pageURLOut struct {
	URL string `json:"url"`
}

var pages = []string{"strategy", "scanner", "dashboard", "market", "compare_venues", "paper", "learn", "glossary", "search"}

func addLinkTool(s *sdk.Server, src *site.Client, defLang string, env *toolEnv) {
	l := newLinks(src)
	pos := func(s *jsonschema.Schema) { one := 1.0; s.Minimum = &one }
	addTool(s, env, &sdk.Tool{Name: "trumae_page_url", Annotations: &sdk.ToolAnnotations{ReadOnlyHint: true},
		InputSchema: schemaFor[pageURLIn](edits{
			"page": oneOf(pages...), "lang": oneOf(api.Langs...),
			"exchange":    oneOf(secrets.Venues...),
			"direction":   oneOf("bullish", "bearish", "neutral"),
			"proficiency": oneOf("novice", "intermediate", "advanced", "expert"),
			"sort":        oneOf("pop", "rewardRisk", "maxProfit", "maxLoss", "credit", "dte", "iv", "delta", "strategy"),
			"width":       pos, "wing_width": pos, "ratio": pos, "strike": positive,
		}),
		Description: "Build the link to the BOSS site page that shows what the user needs, already set up: a strategy's live page for a given venue, expiry and strike; the scanner with filters; a dashboard; an article. Give the user this URL whenever seeing it beats reading about it (payoff charts, live Greeks, costs, rankings, paper trading)."},
		func(ctx context.Context, _ *sdk.CallToolRequest, in pageURLIn) (*sdk.CallToolResult, pageURLOut, error) {
			lang, err := resolveLang(in.Lang, defLang)
			if err != nil {
				return nil, pageURLOut{}, err
			}
			if l.base == "" {
				return nil, pageURLOut{}, &Error{Code: CodeSiteUnavailable, Message: "no BOSS site configured"}
			}
			u, err := buildPageURL(ctx, l, src, lang, in)
			if err != nil {
				return nil, pageURLOut{}, err
			}
			return nil, pageURLOut{URL: u}, nil
		})
}

func buildPageURL(ctx context.Context, l links, src *site.Client, lang string, in pageURLIn) (string, error) {
	q := url.Values{}
	set := func(k, v string) {
		if v != "" {
			q.Set(k, v)
		}
	}
	// expiryParam turns a YYYY-MM-DD the agent got from
	// market_list_expiries into the exact timestamp the page keys on.
	expiryParam := func(date string) (string, error) {
		if in.Exchange == "" || in.Currency == "" {
			return "", invalidArgument("expiry needs exchange and currency")
		}
		ex, err := src.Expiries(ctx, in.Exchange, strings.ToUpper(in.Currency))
		if err != nil {
			return "", siteErr(err)
		}
		for _, e := range ex.Expiries {
			if e.Date == date {
				return unix(e.Expiry), nil
			}
		}
		return "", notFound("no %s %s expiry on %s; market_list_expiries lists them", in.Exchange, in.Currency, date)
	}
	venue := func() {
		set("exchange", in.Exchange)
		set("currency", strings.ToUpper(in.Currency))
	}

	switch in.Page {
	case "strategy":
		if in.Slug == "" {
			return "", invalidArgument("page=strategy needs slug")
		}
		// A link to a page that doesn't exist is worse than none.
		if _, err := src.Strategy(ctx, in.Slug, lang); err != nil {
			return "", siteErr(err)
		}
		venue()
		if in.Expiry != "" {
			e, err := expiryParam(in.Expiry)
			if err != nil {
				return "", err
			}
			q.Set("expiry", e)
		} else if in.Strike != 0 {
			return "", invalidArgument("a strike only means something on an expiry's ladder: pass expiry too")
		}
		if in.Strike != 0 {
			q.Set("strike", strconv.FormatFloat(in.Strike, 'f', -1, 64))
		}
		if in.FarExpiry != "" {
			e, err := expiryParam(in.FarExpiry)
			if err != nil {
				return "", err
			}
			q.Set("far_expiry", e)
		}
		for k, v := range map[string]int{"width": in.Width, "wing_width": in.WingWidth, "ratio": in.Ratio} {
			if v > 0 {
				q.Set(k, strconv.Itoa(v))
			}
		}
		return l.page(lang, "/strategy/"+url.PathEscape(in.Slug), q), nil
	case "scanner":
		venue()
		set("direction", in.Direction)
		set("proficiency", in.Proficiency)
		set("strategy", in.Slug)
		if in.MinDTE > 0 {
			q.Set("min_dte", strconv.Itoa(in.MinDTE))
		}
		if in.MaxDTE > 0 {
			q.Set("max_dte", strconv.Itoa(in.MaxDTE))
		}
		if in.Sort != "" {
			q.Set("sort", in.Sort)
			q.Set("desc", "1")
		}
		return l.page(lang, "/scanner", q), nil
	case "dashboard":
		venue()
		if in.Expiry != "" {
			e, err := expiryParam(in.Expiry)
			if err != nil {
				return "", err
			}
			q.Set("expiry", e)
		}
		return l.page(lang, "/dashboard", q), nil
	case "learn":
		if in.Slug == "" {
			return l.page(lang, "/learn", nil), nil
		}
		a, err := src.Article(ctx, in.Slug, lang)
		if err != nil {
			return "", siteErr(err)
		}
		return l.page(lang, a.Path, nil), nil
	case "search":
		set("q", in.Query)
		return l.page(lang, "/search", q), nil
	case "market":
		return l.page(lang, "/market", nil), nil
	case "compare_venues":
		return l.page(lang, "/compare/venues", nil), nil
	case "paper":
		return l.page(lang, "/paper", nil), nil
	case "glossary":
		return l.page(lang, "/glossary", nil), nil
	}
	return "", invalidArgument("unknown page %q", in.Page)
}
