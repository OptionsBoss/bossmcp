package mcp

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/trumae/goboss/internal/api"
	"github.com/trumae/goboss/internal/api/apiserver"
	"github.com/trumae/goboss/internal/pool"
	"github.com/trumae/goboss/internal/strategy"

	"github.com/trumae/goboss/bossmcp/internal/site"
)

// connectClient runs NewServer against a real SDK client over an
// in-memory transport, so these tests exercise exactly what an MCP client
// sees on the wire: schemas, structured output, IsError, resource matching.
func connectClient(t *testing.T, defLang string) *sdk.ClientSession {
	t.Helper()
	return connectWith(t, Config{Version: "test", Lang: defLang, Site: newSite(t, nil)})
}

// newSite is a site.Client talking to the real API handler (what
// trumae.tech serves) in process.
func newSite(t *testing.T, p *pool.Pool) *site.Client {
	t.Helper()
	srv := httptest.NewServer(apiserver.Handler(p))
	t.Cleanup(srv.Close)
	return site.New(srv.URL)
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
	cs := connectClient(t, "en")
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

// The tools are a faithful proxy of the site's API: same strategies, in
// the requested language, the daemon's language by default.
func TestToolsProxyTheSite(t *testing.T) {
	cs := connectClient(t, "pt")
	var list listStrategiesOut
	call(t, cs, "trumae_list_strategies", nil, &list)
	if len(list.Strategies) != len(strategy.Strategies) || list.Strategies[0].Name != strategy.Localized(strategy.Strategies[0], "pt").Name {
		t.Fatalf("default lang isn't the daemon's pt: %+v", list.Strategies[:1])
	}
	call(t, cs, "trumae_list_strategies", map[string]any{"lang": "en"}, &list)
	if list.Strategies[0].Name != strategy.Strategies[0].Name {
		t.Fatal("lang argument ignored")
	}
	var res searchOut
	call(t, cs, "trumae_search", map[string]any{"query": "lancamento"}, &res)
	if !slices.ContainsFunc(res.Results, func(r api.SearchResult) bool { return r.Key == "short-call" }) {
		t.Fatalf("search = %+v", res.Results)
	}
	var arts listArticlesOut
	call(t, cs, "trumae_list_articles", nil, &arts)
	if len(arts.Articles) == 0 {
		t.Fatal("no articles")
	}
}

// Markdown links come from the site as site paths and reach the AI as
// trumae:// resources it can read.
func TestMarkdownLinksBecomeResources(t *testing.T) {
	cs := connectClient(t, "en")
	var st api.Strategy
	call(t, cs, "trumae_get_strategy", map[string]any{"slug": "short-iron-condor"}, &st)
	if !strings.Contains(st.Markdown, "](trumae://strategies/") || strings.Contains(st.Markdown, "](/") {
		t.Fatalf("strategy links not rewritten:\n%s", st.Markdown)
	}
	var art api.Article
	call(t, cs, "trumae_get_concept", map[string]any{"key": "delta"}, &art)
	if strings.Contains(art.Markdown, "](/") || !strings.Contains(art.Markdown, "](trumae://") {
		t.Fatalf("article links not rewritten")
	}
	var g api.GlossaryEntry
	call(t, cs, "trumae_get_glossary", map[string]any{"term": "delta"}, &g)
	if !strings.Contains(g.Markdown, "(trumae://articles/greeks/delta)") {
		t.Fatalf("glossary markdown = %q", g.Markdown)
	}
}

func TestToolErrorsAreStructured(t *testing.T) {
	cs := connectClient(t, "en")
	if code := callErr(t, cs, "trumae_get_strategy", map[string]any{"slug": "no-such-strategy"}); code != CodeNotFound {
		t.Errorf("unknown slug: %q", code)
	}
	if code := callErr(t, cs, "trumae_list_strategies", map[string]any{"lang": "fr"}); code != CodeInvalidArgument {
		t.Errorf("unsupported lang: %q", code)
	}
	down := connectWith(t, Config{Version: "test", Lang: "en", Site: site.New("http://127.0.0.1:1")})
	if code := callErr(t, down, "trumae_list_strategies", nil); code != CodeSiteUnavailable {
		t.Errorf("site down: %q", code)
	}
}

func TestReadResources(t *testing.T) {
	cs := connectClient(t, "en")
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
	if md := read("trumae://strategies/covered-call?lang=pt"); !strings.HasPrefix(md, "# "+pt.Name+"\n") {
		t.Fatalf("strategy markdown:\n%s", md)
	}
	if md := read("trumae://concepts/delta"); !strings.Contains(md, "## ") || strings.Contains(md, "<p>") {
		t.Fatalf("concept markdown:\n%s", md)
	}
	if md := read("trumae://articles/greeks/delta"); !strings.HasPrefix(md, "# ") {
		t.Fatalf("article markdown:\n%s", md)
	}
	if md := read("trumae://glossary/delta"); !strings.Contains(md, "trumae://articles/greeks/delta") {
		t.Fatalf("glossary markdown:\n%s", md)
	}
	if _, err := cs.ReadResource(ctx, &sdk.ReadResourceParams{URI: "trumae://strategies/nope"}); err == nil {
		t.Fatal("unknown strategy resource read succeeded")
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
