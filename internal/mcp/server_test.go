package mcp

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/trumae/goboss/internal/i18n"
	"github.com/trumae/goboss/internal/learn"
	"github.com/trumae/goboss/internal/strategy"
)

// connectClient runs NewServer against a real SDK client over an
// in-memory transport, so these tests exercise exactly what an MCP client
// sees on the wire: schemas, structured output, IsError, resource matching.
func connectClient(t *testing.T, defLang i18n.Lang) *sdk.ClientSession {
	t.Helper()
	return connectWith(t, Config{Version: "test", Lang: defLang})
}

func connectWith(t *testing.T, cfg Config) *sdk.ClientSession {
	t.Helper()
	ctx := context.Background()
	ct, st := sdk.NewInMemoryTransports()
	ss, err := NewServer(cfg).Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ss.Close() })
	cs, err := sdk.NewClient(&sdk.Implementation{Name: "test"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs
}

// call invokes a tool and decodes its structured output into out,
// failing the test on a tool error.
func call(t *testing.T, cs *sdk.ClientSession, name string, args map[string]any, out any) {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &sdk.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	if res.IsError {
		t.Fatalf("%s returned a tool error: %s", name, toolText(res))
	}
	b, _ := json.Marshal(res.StructuredContent)
	if err := json.Unmarshal(b, out); err != nil {
		t.Fatalf("%s: decoding output: %v", name, err)
	}
}

// callErr invokes a tool expected to fail and returns its error code.
func callErr(t *testing.T, cs *sdk.ClientSession, name string, args map[string]any) ErrorCode {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &sdk.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: protocol error %v, want a tool error", name, err)
	}
	if !res.IsError {
		t.Fatalf("%s succeeded, want a tool error", name)
	}
	var e Error
	if err := json.Unmarshal([]byte(toolText(res)), &e); err != nil {
		t.Fatalf("%s: error content %q isn't a structured Error: %v", name, toolText(res), err)
	}
	return e.Code
}

func toolText(res *sdk.CallToolResult) string {
	for _, c := range res.Content {
		if tc, ok := c.(*sdk.TextContent); ok {
			return tc.Text
		}
	}
	return ""
}

func TestListToolsIsTheConsultativeSet(t *testing.T) {
	cs := connectClient(t, i18n.EN)
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range res.Tools {
		names = append(names, tool.Name)
		if tool.Annotations == nil || !tool.Annotations.ReadOnlyHint {
			t.Errorf("%s is not annotated read-only", tool.Name)
		}
	}
	slices.Sort(names)
	want := []string{"trumae_get_concept", "trumae_get_glossary", "trumae_get_strategy",
		"trumae_list_articles", "trumae_list_strategies", "trumae_search"}
	if !slices.Equal(names, want) {
		t.Fatalf("tools = %v, want %v", names, want)
	}
}

// PROMPT.md phase 2's done criterion: every strategy, in all three
// languages, matching what the site itself renders (strategy.Localized is
// the very function internal/web uses).
func TestListStrategiesAllLanguages(t *testing.T) {
	cs := connectClient(t, i18n.EN)
	for _, lang := range i18n.All {
		var out listStrategiesOut
		call(t, cs, "trumae_list_strategies", map[string]any{"lang": string(lang)}, &out)
		if len(out.Strategies) != len(strategy.Strategies) {
			t.Fatalf("%s: %d strategies, want %d", lang, len(out.Strategies), len(strategy.Strategies))
		}
		for i, s := range out.Strategies {
			want := strategy.Localized(strategy.Strategies[i], string(lang))
			if s.Slug != want.Slug || s.Name != want.Name {
				t.Fatalf("%s: strategy %d = %s %q, want %s %q", lang, i, s.Slug, s.Name, want.Slug, want.Name)
			}
		}
	}
}

func TestDefaultLangIsTheDaemonsNotEnglish(t *testing.T) {
	cs := connectClient(t, i18n.PT)
	var out getStrategyOut
	call(t, cs, "trumae_get_strategy", map[string]any{"slug": "covered-call"}, &out)
	want := strategy.Localized(mustStrategy(t, "covered-call"), "pt")
	if out.Name != want.Name || out.Name == mustStrategy(t, "covered-call").Name {
		t.Fatalf("name = %q, want the Portuguese %q", out.Name, want.Name)
	}
	if out.Classification.Direction != i18n.T(i18n.PT, "enum."+want.Direction.String()) {
		t.Fatalf("direction %q isn't localized to pt", out.Classification.Direction)
	}
}

func TestGetStrategyMatchesCatalog(t *testing.T) {
	cs := connectClient(t, i18n.EN)
	for _, lang := range i18n.All {
		var out getStrategyOut
		call(t, cs, "trumae_get_strategy", map[string]any{"slug": "short-iron-condor", "lang": string(lang)}, &out)
		want := strategy.Localized(mustStrategy(t, "short-iron-condor"), string(lang))
		if out.Description != want.Description || out.Context != want.Context ||
			!slices.Equal(out.Setup, want.Setup) || !slices.Equal(out.Pros, want.Pros) {
			t.Fatalf("%s: text differs from strategy.Localized", lang)
		}
		if len(out.Legs) != len(want.Legs) {
			t.Fatalf("%s: %d legs, want %d", lang, len(out.Legs), len(want.Legs))
		}
		for i, l := range want.Legs {
			if out.Legs[i].StrikeOffset != l.StrikeOffset || out.Legs[i].Ratio != l.Ratio ||
				out.Legs[i].WidthAdjustable != l.WidthAdjustable {
				t.Fatalf("%s: leg %d = %+v, want %+v", lang, i, out.Legs[i], l)
			}
		}
		if len(out.Related) != len(want.LookAlikes) {
			t.Fatalf("%s: %d related, want %d", lang, len(out.Related), len(want.LookAlikes))
		}
	}
}

func TestToolErrorsAreStructured(t *testing.T) {
	cs := connectClient(t, i18n.EN)
	if code := callErr(t, cs, "trumae_get_strategy", map[string]any{"slug": "no-such-strategy"}); code != CodeNotFound {
		t.Errorf("unknown slug: code %q, want %q", code, CodeNotFound)
	}
	if code := callErr(t, cs, "trumae_list_strategies", map[string]any{"lang": "fr"}); code != CodeInvalidArgument {
		t.Errorf("unsupported lang: code %q, want %q", code, CodeInvalidArgument)
	}
	if code := callErr(t, cs, "trumae_get_concept", map[string]any{"key": "no-such-concept"}); code != CodeNotFound {
		t.Errorf("unknown concept: code %q, want %q", code, CodeNotFound)
	}
}

func TestSearchCoversStrategiesArticlesAndGlossary(t *testing.T) {
	cs := connectClient(t, i18n.EN)
	var out searchOut
	call(t, cs, "trumae_search", map[string]any{"query": "condor"}, &out)
	if len(out.Results) == 0 || out.Results[0].Kind != "strategy" || !strings.Contains(strings.ToLower(out.Results[0].Name), "condor") {
		t.Fatalf("condor: first result %+v, want a strategy named condor", out.Results)
	}

	call(t, cs, "trumae_search", map[string]any{"query": "DELTA"}, &out)
	kinds := map[string]bool{}
	for _, r := range out.Results {
		kinds[r.Kind] = true
	}
	if !kinds["article"] || !kinds["glossary"] {
		t.Fatalf("delta: kinds %v, want article and glossary results", kinds)
	}

	// Same accent-insensitive matcher as the site's /search.
	call(t, cs, "trumae_search", map[string]any{"query": "lancamento", "lang": "pt"}, &out)
	if !slices.ContainsFunc(out.Results, func(r searchResult) bool { return r.Key == "short-call" }) {
		t.Fatalf("pt lancamento: %+v, want short-call", out.Results)
	}

	call(t, cs, "trumae_search", map[string]any{"query": "   "}, &out)
	if len(out.Results) != 0 {
		t.Fatalf("blank query matched %d results", len(out.Results))
	}
}

func TestGetConceptByConceptOrArticleKey(t *testing.T) {
	cs := connectClient(t, i18n.EN)
	var byConcept, byArticle getConceptOut
	call(t, cs, "trumae_get_concept", map[string]any{"key": "implied-volatility"}, &byConcept)
	call(t, cs, "trumae_get_concept", map[string]any{"key": "options/implied-volatility"}, &byArticle)
	if byConcept.Key != "options/implied-volatility" || byConcept.BodyMarkdown != byArticle.BodyMarkdown {
		t.Fatalf("concept key and article key resolve differently: %q vs %q", byConcept.Key, byArticle.Key)
	}
	a, _ := learn.Find("options", "implied-volatility")
	if want := learn.Localized(a, "en").Title; byConcept.Title != want {
		t.Fatalf("title %q, want %q", byConcept.Title, want)
	}
}

// CLAUDE.md: no article is published unreviewed. BOSSMCP has no
// -learn-drafts equivalent, so an unreviewed article must not exist here
// at all -- not in the list, not by key, not in search.
func TestUnreviewedArticlesAreInvisible(t *testing.T) {
	i := slices.IndexFunc(learn.Articles, func(a learn.Article) bool { return a.Group == "greeks" && a.Slug == "vega" })
	learn.Articles[i].Reviewed = false
	t.Cleanup(func() { learn.Articles[i].Reviewed = true })

	cs := connectClient(t, i18n.EN)
	var list listArticlesOut
	call(t, cs, "trumae_list_articles", nil, &list)
	for _, a := range list.Articles {
		if a.Key == "greeks/vega" {
			t.Fatal("unreviewed article listed")
		}
	}
	if code := callErr(t, cs, "trumae_get_concept", map[string]any{"key": "vega"}); code != CodeNotFound {
		t.Fatalf("unreviewed article by concept key: code %q", code)
	}
	var s searchOut
	call(t, cs, "trumae_search", map[string]any{"query": "vega"}, &s)
	for _, r := range s.Results {
		if r.Kind == "article" && r.Key == "greeks/vega" {
			t.Fatal("unreviewed article in search results")
		}
	}
	if _, err := cs.ReadResource(context.Background(), &sdk.ReadResourceParams{URI: "trumae://articles/greeks/vega"}); err == nil {
		t.Fatal("unreviewed article readable as a resource")
	}
}

func TestGetGlossary(t *testing.T) {
	cs := connectClient(t, i18n.EN)
	var out getGlossaryOut
	call(t, cs, "trumae_get_glossary", map[string]any{"term": "delta"}, &out)
	if want := i18n.Glossary(i18n.EN)[0]; out.Term != want.Term || out.Definition != want.Definition {
		t.Fatalf("delta = %+v, want %+v", out, want)
	}
	if out.Related == nil || out.Related.Key != "greeks/delta" {
		t.Fatalf("delta related = %+v, want greeks/delta", out.Related)
	}
	call(t, cs, "trumae_get_glossary", map[string]any{"term": "implied-volatility", "lang": "es"}, &out)
	if !strings.Contains(strings.ToLower(out.Term), "volatilidad") {
		t.Fatalf("concept key lookup in es = %q", out.Term)
	}
	if code := callErr(t, cs, "trumae_get_glossary", map[string]any{"term": "zzz"}); code != CodeNotFound {
		t.Fatalf("unknown term: code %q", code)
	}
}

func TestReadResources(t *testing.T) {
	cs := connectClient(t, i18n.EN)
	ctx := context.Background()
	read := func(uri string) string {
		t.Helper()
		res, err := cs.ReadResource(ctx, &sdk.ReadResourceParams{URI: uri})
		if err != nil {
			t.Fatalf("%s: %v", uri, err)
		}
		return res.Contents[0].Text
	}

	pt := strategy.Localized(mustStrategy(t, "covered-call"), "pt")
	if md := read("trumae://strategies/covered-call?lang=pt"); !strings.HasPrefix(md, "# "+pt.Name+"\n") ||
		!strings.Contains(md, "## "+i18n.T(i18n.PT, "strategy.legs")) {
		t.Fatalf("strategy markdown:\n%s", md)
	}
	if md := read("trumae://concepts/delta"); !strings.Contains(md, "## ") || strings.Contains(md, "<p>") {
		t.Fatalf("concept markdown still has HTML or no sections:\n%s", md)
	}
	if md := read("trumae://glossary/delta"); !strings.Contains(md, "trumae://articles/greeks/delta") {
		t.Fatalf("glossary markdown doesn't link its article:\n%s", md)
	}
	if _, err := cs.ReadResource(ctx, &sdk.ReadResourceParams{URI: "trumae://strategies/nope"}); err == nil {
		t.Fatal("unknown strategy resource read succeeded")
	}

	// Every concrete resource listed must actually be readable.
	res, err := cs.ListResources(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Resources) != len(strategy.Strategies)+len(learn.Articles) {
		t.Fatalf("%d resources listed", len(res.Resources))
	}
	for _, r := range res.Resources {
		read(r.URI)
	}
}

func mustStrategy(t *testing.T, slug string) strategy.StrategyInfo {
	t.Helper()
	info, ok := strategy.BySlug(slug)
	if !ok {
		t.Fatalf("no strategy %q", slug)
	}
	return info
}
