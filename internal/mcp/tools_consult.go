package mcp

import (
	"context"
	"errors"
	"regexp"
	"slices"

	"github.com/google/jsonschema-go/jsonschema"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/trumae/goboss/internal/api"

	"github.com/trumae/goboss/bossmcp/internal/site"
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

type listStrategiesOut struct {
	Strategies []api.StrategySummary `json:"strategies"`
}

type listArticlesOut struct {
	Articles []api.ArticleSummary `json:"articles"`
}

type searchOut struct {
	Results []api.SearchResult `json:"results"`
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
		return &Error{Code: ErrorCode(ce.Code), Message: ce.Message}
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
			return nil, listStrategiesOut{Strategies: list}, nil
		})

	addTool(s, env, &sdk.Tool{Name: "trumae_get_strategy", Annotations: ro,
		InputSchema: schemaFor[getStrategyIn](langEnum),
		Description: "Get one option strategy's full reference text: description, setup, legs, context, risk profile, pros/cons, effect of time and volatility, related strategies, plus the whole thing as markdown."},
		func(ctx context.Context, _ *sdk.CallToolRequest, in getStrategyIn) (*sdk.CallToolResult, api.Strategy, error) {
			lang, err := resolveLang(in.Lang, defLang)
			if err != nil {
				return nil, api.Strategy{}, err
			}
			st, err := src.Strategy(ctx, in.Slug, lang)
			if err != nil {
				return nil, api.Strategy{}, siteErr(err)
			}
			st.Markdown = toURIs(st.Markdown)
			return nil, st, nil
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
			return nil, searchOut{Results: res}, nil
		})

	addTool(s, env, &sdk.Tool{Name: "trumae_get_concept", Annotations: ro,
		InputSchema: schemaFor[getConceptIn](langEnum),
		Description: "Get the knowledge-base article explaining an options concept, as markdown."},
		func(ctx context.Context, _ *sdk.CallToolRequest, in getConceptIn) (*sdk.CallToolResult, api.Article, error) {
			lang, err := resolveLang(in.Lang, defLang)
			if err != nil {
				return nil, api.Article{}, err
			}
			art, err := src.Article(ctx, in.Key, lang)
			if err != nil {
				return nil, api.Article{}, siteErr(err)
			}
			art.Markdown = toURIs(art.Markdown)
			return nil, art, nil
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
			return nil, listArticlesOut{Articles: list}, nil
		})

	addTool(s, env, &sdk.Tool{Name: "trumae_get_glossary", Annotations: ro,
		InputSchema: schemaFor[getGlossaryIn](langEnum),
		Description: "Look up a glossary term's short definition, plus the article that explains it in depth when there is one."},
		func(ctx context.Context, _ *sdk.CallToolRequest, in getGlossaryIn) (*sdk.CallToolResult, api.GlossaryEntry, error) {
			lang, err := resolveLang(in.Lang, defLang)
			if err != nil {
				return nil, api.GlossaryEntry{}, err
			}
			g, err := src.Glossary(ctx, in.Term, lang)
			if err != nil {
				return nil, api.GlossaryEntry{}, siteErr(err)
			}
			g.Markdown = toURIs(g.Markdown)
			return nil, g, nil
		})
}
