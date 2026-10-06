package mcp

import (
	"context"
	"strings"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/trumae/goboss/internal/i18n"
	"github.com/trumae/goboss/internal/learn"
	"github.com/trumae/goboss/internal/strategy"
)

// The consultative tools (PROMPT.md §5.1): read-only views of the site's
// content, no consent, no venue access. Each takes an optional lang that
// overrides the daemon's own default (-lang), never the other way round:
// the human configures what language BOSSMCP answers in, not the AI.

type langArg struct {
	Lang string `json:"lang,omitempty" jsonschema:"content language: en, es or pt; defaults to the language BOSSMCP is configured with"`
}

type classification struct {
	Proficiency string `json:"proficiency"`
	Direction   string `json:"direction"`
	Volatility  string `json:"volatility"`
	Risk        string `json:"risk"`
	Reward      string `json:"reward"`
	Type        string `json:"type"`
}

func classify(info strategy.StrategyInfo, lang i18n.Lang) classification {
	return classification{
		Proficiency: enum(lang, info.Proficiency),
		Direction:   enum(lang, info.Direction),
		Volatility:  enum(lang, info.Volatility),
		Risk:        enum(lang, info.Risk),
		Reward:      enum(lang, info.Reward),
		Type:        enum(lang, info.Type),
	}
}

type strategySummary struct {
	Slug           string         `json:"slug"`
	Name           string         `json:"name"`
	Classification classification `json:"classification"`
	URI            string         `json:"uri"`
}

type listStrategiesOut struct {
	Strategies []strategySummary `json:"strategies"`
}

type getStrategyIn struct {
	Slug string `json:"slug" jsonschema:"strategy slug, as returned by trumae_list_strategies or trumae_search"`
	langArg
}

type leg struct {
	Right        string `json:"right"`
	Position     string `json:"position"`
	Ratio        int    `json:"ratio"`
	StrikeOffset int    `json:"strike_offset" jsonschema:"strikes away from the at-the-money strike on the expiry's strike ladder; 0 is ATM"`
	FarExpiry    bool   `json:"far_expiry,omitempty" jsonschema:"leg belongs to a later expiry (calendars and diagonals)"`
	// The two shape knobs BOSS's strategy page exposes; telling the AI
	// which legs they move keeps it from presenting a default width as
	// part of the strategy's definition.
	WidthAdjustable bool `json:"width_adjustable,omitempty"`
	RatioAdjustable bool `json:"ratio_adjustable,omitempty"`
}

type strategyLink struct {
	Slug string `json:"slug"`
	Name string `json:"name"`
}

type getStrategyOut struct {
	Slug             string         `json:"slug"`
	Name             string         `json:"name"`
	Classification   classification `json:"classification"`
	Description      string         `json:"description"`
	Setup            []string       `json:"setup"`
	Legs             []leg          `json:"legs"`
	Context          string         `json:"context"`
	RiskProfile      string         `json:"risk_profile"`
	Pros             []string       `json:"pros"`
	Cons             []string       `json:"cons"`
	TimeEffect       string         `json:"time_effect"`
	VolatilityEffect string         `json:"volatility_effect"`
	Related          []strategyLink `json:"related"`
	URI              string         `json:"uri"`
}

type searchIn struct {
	Query string `json:"query" jsonschema:"text to look for, case- and accent-insensitive"`
	langArg
}

type searchResult struct {
	Kind    string `json:"kind" jsonschema:"strategy, article or glossary"`
	Key     string `json:"key" jsonschema:"slug for a strategy, key for an article or glossary term; pass it to the matching trumae_get_* tool"`
	Name    string `json:"name"`
	Snippet string `json:"snippet"`
	URI     string `json:"uri"`
}

type searchOut struct {
	Results []searchResult `json:"results"`
}

type getConceptIn struct {
	Key string `json:"key" jsonschema:"concept key (e.g. implied-volatility) or article key (e.g. options/implied-volatility)"`
	langArg
}

type getConceptOut struct {
	Key          string         `json:"key"`
	Title        string         `json:"title"`
	Definition   string         `json:"definition"`
	BodyMarkdown string         `json:"body_markdown"`
	Strategies   []strategyLink `json:"strategies"`
	URI          string         `json:"uri"`
}

type articleSummary struct {
	Key        string   `json:"key"`
	Title      string   `json:"title"`
	Definition string   `json:"definition"`
	Concepts   []string `json:"concepts"`
	URI        string   `json:"uri"`
}

type listArticlesOut struct {
	Articles []articleSummary `json:"articles"`
}

type getGlossaryIn struct {
	Term string `json:"term" jsonschema:"glossary term (e.g. Delta, Breakeven) or concept key"`
	langArg
}

type getGlossaryOut struct {
	Term       string `json:"term"`
	Definition string `json:"definition"`
	// Related is the knowledge-base article explaining the term in depth,
	// when one is published.
	Related *articleSummary `json:"related,omitempty"`
	URI     string          `json:"uri"`
}

func summarizeArticle(a learn.Article, lang i18n.Lang) articleSummary {
	c := learn.Localized(a, string(lang))
	return articleSummary{
		Key: articleKey(a), Title: c.Title, Definition: c.Definition,
		Concepts: append([]string{}, a.Concepts...), URI: articleURI(a),
	}
}

func strategyLinks(slugs []string, lang i18n.Lang) []strategyLink {
	out := []strategyLink{}
	for _, slug := range slugs {
		if info, err := lookupStrategy(slug, lang); err == nil {
			out = append(out, strategyLink{Slug: slug, Name: info.Name})
		}
	}
	return out
}

func addConsultTools(s *sdk.Server, defLang i18n.Lang, a *Audit) {
	ro := &sdk.ToolAnnotations{ReadOnlyHint: true}

	addTool(s, a, &sdk.Tool{
		Name:        "trumae_list_strategies",
		Description: "List every option strategy BOSS (trumae.tech) documents, with its classification.",
		Annotations: ro,
	}, func(_ context.Context, _ *sdk.CallToolRequest, in langArg) (*sdk.CallToolResult, listStrategiesOut, error) {
		lang, err := resolveLang(in.Lang, defLang)
		if err != nil {
			return nil, listStrategiesOut{}, err
		}
		out := listStrategiesOut{Strategies: make([]strategySummary, 0, len(strategy.Strategies))}
		for _, info := range strategy.Strategies {
			info = strategy.Localized(info, string(lang))
			out.Strategies = append(out.Strategies, strategySummary{
				Slug: info.Slug, Name: info.Name, Classification: classify(info, lang), URI: strategyURI(info.Slug),
			})
		}
		return nil, out, nil
	})

	addTool(s, a, &sdk.Tool{
		Name:        "trumae_get_strategy",
		Description: "Get one option strategy's full reference text: description, setup, legs, context, risk profile, pros/cons, effect of time and volatility, related strategies.",
		Annotations: ro,
	}, func(_ context.Context, _ *sdk.CallToolRequest, in getStrategyIn) (*sdk.CallToolResult, getStrategyOut, error) {
		lang, err := resolveLang(in.Lang, defLang)
		if err != nil {
			return nil, getStrategyOut{}, err
		}
		info, err := lookupStrategy(in.Slug, lang)
		if err != nil {
			return nil, getStrategyOut{}, err
		}
		out := getStrategyOut{
			Slug: info.Slug, Name: info.Name, Classification: classify(info, lang),
			Description: info.Description, Setup: info.Setup, Context: info.Context,
			RiskProfile: info.RiskProfileText, Pros: info.Pros, Cons: info.Cons,
			TimeEffect: info.TimeEffect, VolatilityEffect: info.VolatilityEffect,
			Related: strategyLinks(info.LookAlikes, lang), URI: strategyURI(info.Slug),
		}
		for _, l := range info.Legs {
			out.Legs = append(out.Legs, leg{
				Right: enum(lang, l.Right), Position: enum(lang, l.Position), Ratio: l.Ratio,
				StrikeOffset: l.StrikeOffset, FarExpiry: l.FarExpiry,
				WidthAdjustable: l.WidthAdjustable, RatioAdjustable: l.RatioAdjustable,
			})
		}
		return nil, out, nil
	})

	addTool(s, a, &sdk.Tool{
		Name:        "trumae_search",
		Description: "Search BOSS's strategies (by name, then description), knowledge-base articles and glossary terms.",
		Annotations: ro,
	}, func(_ context.Context, _ *sdk.CallToolRequest, in searchIn) (*sdk.CallToolResult, searchOut, error) {
		lang, err := resolveLang(in.Lang, defLang)
		if err != nil {
			return nil, searchOut{}, err
		}
		return nil, searchOut{Results: search(in.Query, lang)}, nil
	})

	addTool(s, a, &sdk.Tool{
		Name:        "trumae_get_concept",
		Description: "Get the knowledge-base article explaining an options concept, as markdown.",
		Annotations: ro,
	}, func(_ context.Context, _ *sdk.CallToolRequest, in getConceptIn) (*sdk.CallToolResult, getConceptOut, error) {
		lang, err := resolveLang(in.Lang, defLang)
		if err != nil {
			return nil, getConceptOut{}, err
		}
		a, err := lookupArticle(in.Key)
		if err != nil {
			return nil, getConceptOut{}, err
		}
		c := learn.Localized(a, string(lang))
		return nil, getConceptOut{
			Key: articleKey(a), Title: c.Title, Definition: c.Definition,
			BodyMarkdown: articleMarkdown(a, lang), Strategies: strategyLinks(a.Strategies, lang),
			URI: articleURI(a),
		}, nil
	})

	addTool(s, a, &sdk.Tool{
		Name:        "trumae_list_articles",
		Description: "List BOSS's published knowledge-base articles (options basics, Greeks, volatility, ...).",
		Annotations: ro,
	}, func(_ context.Context, _ *sdk.CallToolRequest, in langArg) (*sdk.CallToolResult, listArticlesOut, error) {
		lang, err := resolveLang(in.Lang, defLang)
		if err != nil {
			return nil, listArticlesOut{}, err
		}
		out := listArticlesOut{Articles: []articleSummary{}}
		for _, a := range learn.Articles {
			if a.Reviewed {
				out.Articles = append(out.Articles, summarizeArticle(a, lang))
			}
		}
		return nil, out, nil
	})

	addTool(s, a, &sdk.Tool{
		Name:        "trumae_get_glossary",
		Description: "Look up a glossary term's short definition, plus the article that explains it in depth when there is one.",
		Annotations: ro,
	}, func(_ context.Context, _ *sdk.CallToolRequest, in getGlossaryIn) (*sdk.CallToolResult, getGlossaryOut, error) {
		lang, err := resolveLang(in.Lang, defLang)
		if err != nil {
			return nil, getGlossaryOut{}, err
		}
		i, e, err := lookupGlossary(in.Term, lang)
		if err != nil {
			return nil, getGlossaryOut{}, err
		}
		out := getGlossaryOut{Term: e.Term, Definition: e.Definition}
		key, a, ok := glossaryConcept(i)
		if ok {
			sum := summarizeArticle(a, lang)
			out.Related = &sum
		}
		if key != "" {
			out.URI = glossaryURI(key)
		}
		return nil, out, nil
	})
}

// search extends strategy.Search -- the exact matcher the site's /search
// page uses -- with published articles and glossary terms. The site keeps
// its search strategy-only on purpose (internal/web/search.go: the nav
// already surfaces the rest); an AI has no nav bar, so here one call
// covers all three.
func search(query string, lang i18n.Lang) []searchResult {
	out := []searchResult{}
	for _, info := range strategy.Search(string(lang), query) {
		out = append(out, searchResult{
			Kind: "strategy", Key: info.Slug, Name: info.Name,
			Snippet: snippet(info.Description, 200), URI: strategyURI(info.Slug),
		})
	}
	needle := strategy.FoldText(strings.TrimSpace(query))
	if needle == "" {
		return out
	}
	for _, a := range learn.Articles {
		if !a.Reviewed {
			continue
		}
		c := learn.Localized(a, string(lang))
		if hasFold(c.Title, needle) || hasFold(c.Definition, needle) {
			out = append(out, searchResult{
				Kind: "article", Key: articleKey(a), Name: c.Title,
				Snippet: snippet(c.Definition, 200), URI: articleURI(a),
			})
		}
	}
	for i, e := range i18n.Glossary(lang) {
		if hasFold(e.Term, needle) || hasFold(e.Definition, needle) {
			key := e.Term
			uri := ""
			if i < len(learn.GlossaryConcepts) {
				key = learn.GlossaryConcepts[i]
				uri = glossaryURI(key)
			}
			out = append(out, searchResult{
				Kind: "glossary", Key: key, Name: e.Term,
				Snippet: snippet(e.Definition, 200), URI: uri,
			})
		}
	}
	return out
}

func hasFold(s, foldedNeedle string) bool {
	return len(foldedNeedle) > 0 && strings.Contains(strategy.FoldText(s), foldedNeedle)
}
