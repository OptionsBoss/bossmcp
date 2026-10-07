package mcp

import (
	"context"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// Every way BOSSMCP hands content to the agent carries the disclaimer, in
// the daemon's language and linking the site's disclaimer page: the last
// text of every successful tool result, the end of every resource, the
// instructions, and every prompt.
func TestDisclaimerEverywhere(t *testing.T) {
	src := newSite(t, nil)
	cs := connectWith(t, Config{Version: "test", Lang: "pt", Site: src})
	ctx := context.Background()
	want := disclaimerText(src, "pt")
	if !strings.Contains(want, "Ferramenta educacional") || !strings.Contains(want, src.URL()+"/pt/disclaimer") {
		t.Fatalf("pt disclaimer = %q", want)
	}
	if !strings.HasSuffix(cs.InitializeResult().Instructions, want) {
		t.Fatal("instructions don't end with the disclaimer")
	}

	for name, args := range map[string]map[string]any{
		"trumae_get_strategy":    {"slug": "long-call"},
		"trumae_list_strategies": nil,
		"trumae_search":          {"query": "delta"},
		"bossmcp_status":         nil,
	} {
		res, err := cs.CallTool(ctx, &sdk.CallToolParams{Name: name, Arguments: args})
		if err != nil || res.IsError {
			t.Fatalf("%s: %v %v", name, err, res)
		}
		last := res.Content[len(res.Content)-1].(*sdk.TextContent).Text
		if last != want || len(res.Content) != 2 || res.StructuredContent == nil {
			t.Fatalf("%s: content %d, last %q", name, len(res.Content), last)
		}
	}
	// An error is not an answer built on BOSSMCP's data: no disclaimer.
	res, _ := cs.CallTool(ctx, &sdk.CallToolParams{Name: "trumae_get_strategy", Arguments: map[string]any{"slug": "nope"}})
	if !res.IsError || len(res.Content) != 1 {
		t.Fatalf("error result = %+v", res.Content)
	}

	r, err := cs.ReadResource(ctx, &sdk.ReadResourceParams{URI: "trumae://strategies/long-call"})
	if err != nil || !strings.HasSuffix(strings.TrimSpace(r.Contents[0].Text), want) {
		t.Fatalf("resource without disclaimer: %v", err)
	}

	p, err := cs.GetPrompt(ctx, &sdk.GetPromptParams{Name: "review_account"})
	if err != nil || !strings.Contains(p.Messages[0].Content.(*sdk.TextContent).Text, "disclaimer") {
		t.Fatalf("prompt without the disclaimer instruction: %v", err)
	}
}

// Resources published from the site go through the same reader as the
// templates: disclaimer added, and closed while the AI is paused.
func TestPublishedResourcesHonorPauseAndDisclaimer(t *testing.T) {
	ctx := context.Background()
	src := newSite(t, nil)
	pause := NewPause(nil)
	srv := NewServer(Config{Version: "test", Lang: "en", Site: src, Pause: pause})
	PublishSiteResources(ctx, srv, src, "en", pause, time.Hour)
	ct, st := sdk.NewInMemoryTransports()
	ss, _ := srv.Connect(ctx, st, nil)
	defer ss.Close()
	cs, err := sdk.NewClient(&sdk.Implementation{Name: "t"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()

	uri := "trumae://articles/greeks/delta"
	r, err := cs.ReadResource(ctx, &sdk.ReadResourceParams{URI: uri})
	if err != nil || !strings.Contains(r.Contents[0].Text, "Educational tool") {
		t.Fatalf("published resource: %v", err)
	}
	pause.For(time.Hour)
	if _, err := cs.ReadResource(ctx, &sdk.ReadResourceParams{URI: uri}); err == nil {
		t.Fatal("published resource readable while paused")
	}
}
