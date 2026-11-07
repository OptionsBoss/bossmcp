package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	api "github.com/OptionsBoss/boss-api"

	"github.com/OptionsBoss/bossmcp/internal/fakesite"
	"github.com/OptionsBoss/bossmcp/internal/site"
)

// connectClient runs NewServer against a real SDK client over an
// in-memory transport, so these tests exercise exactly what an MCP client
// sees on the wire: schemas, structured output, IsError, resource matching.
func connectClient(t *testing.T, defLang string) *sdk.ClientSession {
	t.Helper()
	return connectWith(t, Config{Version: "test", Lang: defLang, Site: newSite(t, nil)})
}

// newSite is a site.Client on a fakesite (internal/fakesite): the BOSS
// site's real, recorded content answers, and quotes as the market.
func newSite(t *testing.T, quotes []api.Quote) *site.Client {
	t.Helper()
	c, _ := newFake(t, quotes)
	return c
}

// newFake is newSite plus the fake itself, for tests that set what the
// scanner or paper endpoints answer, or check what was asked.
func newFake(t *testing.T, quotes []api.Quote) (*site.Client, *fakesite.Site) {
	t.Helper()
	fs := fakesite.New(t)
	fs.Quotes = quotes
	return site.New(fs.URL()), fs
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

// callInvalid invokes a tool with arguments that must be refused as
// invalid: either by the input schema (the SDK validates enums and bounds
// before any handler runs, answering in its own words) or by the handler's
// own checks (a structured invalid_argument).
func callInvalid(t *testing.T, cs *sdk.ClientSession, name string, args map[string]any) {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &sdk.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: protocol error %v, want a tool error", name, err)
	}
	if !res.IsError {
		t.Fatalf("%s %v succeeded, want it refused as invalid", name, args)
	}
	text := toolText(res)
	var e Error
	if strings.HasPrefix(text, `validating "arguments"`) || (json.Unmarshal([]byte(text), &e) == nil && e.Code == CodeInvalidArgument) {
		return
	}
	t.Fatalf("%s %v: %q is neither a schema rejection nor invalid_argument", name, args, text)
}

func toolText(res *sdk.CallToolResult) string {
	for _, c := range res.Content {
		if tc, ok := c.(*sdk.TextContent); ok {
			return tc.Text
		}
	}
	return ""
}

func TestListToolsIsTheReadOnlySet(t *testing.T) {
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
	want := []string{"bossmcp_status", "market_get_chain", "market_get_quote", "market_list_expiries", "market_list_markets", "market_scan",
		"paper_analyze", "paper_suggest_adjustments",
		"trumae_get_concept", "trumae_get_glossary", "trumae_get_strategy",
		"trumae_list_articles", "trumae_list_strategies", "trumae_page_url", "trumae_search"}
	if !slices.Equal(names, want) {
		t.Fatalf("tools = %v, want %v", names, want)
	}
}

// The tools are a faithful proxy of the site's API: same strategies, in
// the requested language, the daemon's language by default.
func TestToolsProxyTheSite(t *testing.T) {
	cs := connectClient(t, "pt")
	var list listStrategiesOut
	// The site's catalog opens with Long Call; Portuguese names keep the
	// English one in parentheses.
	call(t, cs, "trumae_list_strategies", nil, &list)
	if len(list.Strategies) < 50 || list.Strategies[0].Slug != "long-call" || list.Strategies[0].Name == "Long Call" ||
		!strings.HasSuffix(list.Strategies[0].Name, "(Long Call)") {
		t.Fatalf("default lang isn't the daemon's pt: %+v", list.Strategies[:1])
	}
	call(t, cs, "trumae_list_strategies", map[string]any{"lang": "en"}, &list)
	if list.Strategies[0].Name != "Long Call" {
		t.Fatal("lang argument ignored")
	}
	var res searchOut
	call(t, cs, "trumae_search", map[string]any{"query": "lancamento"}, &res)
	if !slices.ContainsFunc(res.Results, func(r searchResultOut) bool { return r.Key == "short-call" }) {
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
	callInvalid(t, cs, "trumae_list_strategies", map[string]any{"lang": "fr"})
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
	if md := read("trumae://strategies/covered-call?lang=pt"); !strings.HasPrefix(md, "# ") || !strings.Contains(strings.SplitN(md, "\n", 2)[0], "(Covered Call)") {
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

// The constraints are part of what the agent reads, not only enforced.
func TestSchemasCarryEnumsAndBounds(t *testing.T) {
	f := newTradingFixture(t, approve)
	res, err := f.cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	props := map[string]map[string]map[string]any{}
	for _, tool := range res.Tools {
		b, _ := json.Marshal(tool.InputSchema)
		var s struct {
			Properties map[string]map[string]any `json:"properties"`
		}
		json.Unmarshal(b, &s)
		props[tool.Name] = s.Properties
	}
	place := props["venue_place_order"]
	if fmt.Sprint(place["side"]["enum"]) != "[buy sell]" || fmt.Sprint(place["order_type"]["enum"]) != "[limit]" ||
		place["amount"]["exclusiveMinimum"] != 0.0 || fmt.Sprint(place["venue"]["enum"]) != "[deribit okx bybit]" {
		t.Fatalf("venue_place_order schema = %v", place)
	}
	batch := props["venue_place_orders"]
	if batch["orders"]["maxItems"] != float64(MaxBatch) || batch["orders"]["minItems"] != 1.0 || fmt.Sprint(batch["on_error"]["enum"]) != "[stop continue]" {
		t.Fatalf("venue_place_orders schema = %v", batch)
	}
	if fmt.Sprint(props["trumae_get_strategy"]["lang"]["enum"]) != "[en es pt]" {
		t.Fatalf("lang enum missing: %v", props["trumae_get_strategy"]["lang"])
	}
}

// Every error code a tool can return is explained to the agent up front.
func TestInstructionsExplainEveryErrorCode(t *testing.T) {
	for _, c := range []ErrorCode{CodeNotFound, CodeInvalidArgument, CodeConsentDenied, CodeConsentTimeout,
		CodeConsentUnavailable, CodePaused, CodeNoAccount, CodeMainnetDisabled, CodeVenueUnsupported,
		CodeVenueError, CodeSiteUnavailable, CodePassRequired, CodePassExpired, CodePassInvalid, CodePlanRequired,
		CodeQuotaExceeded} {
		if !strings.Contains(instructions, string(c)) {
			t.Errorf("instructions don't mention %q", c)
		}
	}
	cs := connectClient(t, "en")
	if got := cs.InitializeResult().Instructions; !strings.HasPrefix(got, instructions) || !strings.Contains(got, "Educational tool") {
		t.Fatalf("instructions not sent at initialize, or without the disclaimer:\n%s", got)
	}
}
