package mcp

import (
	"context"
	"errors"
	"regexp"
	"slices"

	"github.com/google/jsonschema-go/jsonschema"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	api "github.com/OptionsBoss/boss-api"

	"github.com/OptionsBoss/bossmcp/internal/site"
)

// The consultative tools (PROMPT.md §5.1): read-only views of the site's
// content, fetched from the published site's API (internal/site) -- no
// consent, no venue access. Each takes an optional lang that overrides the
// daemon's own default (-lang), never the other way round: the human
// configures what language BOSSMCP answers in, not the AI.

const CodeSiteUnavailable ErrorCode = "site_unavailable"

type langArg struct {
	Lang string `json:"lang,omitempty" jsonschema:"content language: en, es or pt; defaults to the language BOSSMCP is configured with"`
}

type getStrategyIn struct {
	Slug string `json:"slug" jsonschema:"strategy slug, as returned by trumae_list_strategies or trumae_search"`
	langArg
}

type searchIn struct {
	Query string `json:"query" jsonschema:"text to look for, case- and accent-insensitive"`
	langArg
}

type getConceptIn struct {
	Key string `json:"key" jsonschema:"concept key (e.g. implied-volatility) or article key (e.g. options/implied-volatility)"`
	langArg
}

type getGlossaryIn struct {
	Term string `json:"term" jsonschema:"glossary term (e.g. Delta, Breakeven) or concept key"`
	langArg
}

// Every piece of content comes back with the URL of the site page that
// shows it (links.go): the agent can send the user there when the live
// page -- payoff chart, Greeks, costs -- explains more than text.

type strategySummaryOut struct {
	api.StrategySummary
	URL string `json:"url" jsonschema:"the BOSS site page for this, in the requested language"`
}

type strategyOut struct {
	api.Strategy
	URL string `json:"url" jsonschema:"the strategy's live page on the BOSS site (payoff, Greeks, costs); trumae_page_url sets venue/expiry/strike"`
}

type articleSummaryOut struct {
	api.ArticleSummary
	URL string `json:"url" jsonschema:"the BOSS site page for this, in the requested language"`
}

type articleOut struct {
	api.Article
	URL string `json:"url" jsonschema:"the article on the BOSS site, with its live widget"`
}

type glossaryOut struct {
	api.GlossaryEntry
	URL string `json:"url" jsonschema:"the article explaining the term, or the site's A-Z glossary"`
}

type searchResultOut struct {
	api.SearchResult
	URL string `json:"url" jsonschema:"the BOSS site page for this, in the requested language"`
}

type listStrategiesOut struct {
	Strategies []strategySummaryOut `json:"strategies"`
}

type listArticlesOut struct {
	Articles []articleSummaryOut `json:"articles"`
}

type searchOut struct {
	Results []searchResultOut `json:"results"`
}

var langEnum = map[string]func(*jsonschema.Schema){"lang": oneOf(api.Langs...)}

func resolveLang(arg string, def string) (string, error) {
	if arg == "" {
		return def, nil
	}
	if !slices.Contains(api.Langs, arg) {
		return "", invalidArgument("unsupported lang %q: use en, es or pt", arg)
	}
	return arg, nil
}

// siteErr turns a site answer into the tool error the AI sees: the
// site's own "not found"/"invalid" keep their code, an unreachable site
// is site_unavailable -- something to retry later, not to correct.
func siteErr(err error) error {
	var ce *api.Error
	if errors.As(err, &ce) {
		return &Error{Code: ErrorCode(ce.Code), Message: apiErrorMessage(ce)}
	}
	var u *site.Unavailable
	if errors.As(err, &u) {
		return &Error{Code: CodeSiteUnavailable, Message: u.Error()}
	}
	return err
}

// The API's markdown links are language-less site paths; BOSSMCP serves
// the same content as trumae:// resources, so a link becomes one the AI
// can follow with resources/read.
var siteLink = regexp.MustCompile(`\]\(/(strategy|learn)/([^)\s]+)\)`)

func toURIs(md string) string {
	return siteLink.ReplaceAllStringFunc(md, func(m string) string {
		p := siteLink.FindStringSubmatch(m)
		if p[1] == "strategy" {
			return "](trumae://strategies/" + p[2] + ")"
		}
		return "](trumae://articles/" + p[2] + ")"
	})
}

func addConsultTools(s *sdk.Server, src *site.Client, defLang string, env *toolEnv) {
	ro := &sdk.ToolAnnotations{ReadOnlyHint: true}
	l := newLinks(src)

	addTool(s, env, &sdk.Tool{Name: "trumae_list_strategies", Annotations: ro,
		InputSchema: schemaFor[langArg](langEnum),
		Description: "List every option strategy BOSS (trumae.tech) documents, with its classification."},
		func(ctx context.Context, _ *sdk.CallToolRequest, in langArg) (*sdk.CallToolResult, listStrategiesOut, error) {
			lang, err := resolveLang(in.Lang, defLang)
			if err != nil {
				return nil, listStrategiesOut{}, err
			}
			list, err := src.Strategies(ctx, lang)
			if err != nil {
				return nil, listStrategiesOut{}, siteErr(err)
			}
			out := listStrategiesOut{Strategies: make([]strategySummaryOut, len(list))}
			for i, st := range list {
				out.Strategies[i] = strategySummaryOut{st, l.page(lang, st.Path, nil)}
			}
			return nil, out, nil
		})

	addTool(s, env, &sdk.Tool{Name: "trumae_get_strategy", Annotations: ro,
		InputSchema: schemaFor[getStrategyIn](langEnum),
		Description: "Get one option strategy's full reference text: description, setup, legs, context, risk profile, pros/cons, effect of time and volatility, related strategies, plus the whole thing as markdown."},
		func(ctx context.Context, _ *sdk.CallToolRequest, in getStrategyIn) (*sdk.CallToolResult, strategyOut, error) {
			lang, err := resolveLang(in.Lang, defLang)
			if err != nil {
				return nil, strategyOut{}, err
			}
			st, err := src.Strategy(ctx, in.Slug, lang)
			if err != nil {
				return nil, strategyOut{}, siteErr(err)
			}
			st.Markdown = toURIs(st.Markdown)
			return nil, strategyOut{st, l.page(lang, st.Path, nil)}, nil
		})

	addTool(s, env, &sdk.Tool{Name: "trumae_search", Annotations: ro,
		InputSchema: schemaFor[searchIn](langEnum),
		Description: "Search BOSS's strategies (by name, then description), knowledge-base articles and glossary terms."},
		func(ctx context.Context, _ *sdk.CallToolRequest, in searchIn) (*sdk.CallToolResult, searchOut, error) {
			lang, err := resolveLang(in.Lang, defLang)
			if err != nil {
				return nil, searchOut{}, err
			}
			res, err := src.Search(ctx, in.Query, lang)
			if err != nil {
				return nil, searchOut{}, siteErr(err)
			}
			out := searchOut{Results: make([]searchResultOut, len(res))}
			for i, r := range res {
				path := r.Path
				if path == "" { // glossary terms have no page of their own
					path = "/glossary"
				}
				out.Results[i] = searchResultOut{r, l.page(lang, path, nil)}
			}
			return nil, out, nil
		})

	addTool(s, env, &sdk.Tool{Name: "trumae_get_concept", Annotations: ro,
		InputSchema: schemaFor[getConceptIn](langEnum),
		Description: "Get the knowledge-base article explaining an options concept, as markdown."},
		func(ctx context.Context, _ *sdk.CallToolRequest, in getConceptIn) (*sdk.CallToolResult, articleOut, error) {
			lang, err := resolveLang(in.Lang, defLang)
			if err != nil {
				return nil, articleOut{}, err
			}
			art, err := src.Article(ctx, in.Key, lang)
			if err != nil {
				return nil, articleOut{}, siteErr(err)
			}
			art.Markdown = toURIs(art.Markdown)
			return nil, articleOut{art, l.page(lang, art.Path, nil)}, nil
		})

	addTool(s, env, &sdk.Tool{Name: "trumae_list_articles", Annotations: ro,
		InputSchema: schemaFor[langArg](langEnum),
		Description: "List BOSS's published knowledge-base articles (options basics, Greeks, volatility, ...)."},
		func(ctx context.Context, _ *sdk.CallToolRequest, in langArg) (*sdk.CallToolResult, listArticlesOut, error) {
			lang, err := resolveLang(in.Lang, defLang)
			if err != nil {
				return nil, listArticlesOut{}, err
			}
			list, err := src.Articles(ctx, lang)
			if err != nil {
				return nil, listArticlesOut{}, siteErr(err)
			}
			out := listArticlesOut{Articles: make([]articleSummaryOut, len(list))}
			for i, a := range list {
				out.Articles[i] = articleSummaryOut{a, l.page(lang, a.Path, nil)}
			}
			return nil, out, nil
		})

	addTool(s, env, &sdk.Tool{Name: "trumae_get_glossary", Annotations: ro,
		InputSchema: schemaFor[getGlossaryIn](langEnum),
		Description: "Look up a glossary term's short definition, plus the article that explains it in depth when there is one."},
		func(ctx context.Context, _ *sdk.CallToolRequest, in getGlossaryIn) (*sdk.CallToolResult, glossaryOut, error) {
			lang, err := resolveLang(in.Lang, defLang)
			if err != nil {
				return nil, glossaryOut{}, err
			}
			g, err := src.Glossary(ctx, in.Term, lang)
			if err != nil {
				return nil, glossaryOut{}, siteErr(err)
			}
			g.Markdown = toURIs(g.Markdown)
			path := "/glossary"
			if g.Related != nil {
				path = g.Related.Path
			}
			return nil, glossaryOut{g, l.page(lang, path, nil)}, nil
		})
}
