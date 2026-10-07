package mcp

import (
	"context"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/trumae/goboss/internal/learn"
	"github.com/trumae/goboss/internal/strategy"

	"github.com/trumae/goboss/bossmcp/internal/site"
)

// Concrete resources arrive once the site answers, and connected clients
// are told the list changed.
func TestPublishSiteResources(t *testing.T) {
	ctx := context.Background()
	ct, st := sdk.NewInMemoryTransports()
	srv := NewServer(Config{Version: "test", Lang: "pt", Site: newSite(t, nil)})
	ss, err := srv.Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	changed := make(chan struct{}, 8)
	cs, err := sdk.NewClient(&sdk.Implementation{Name: "t"}, &sdk.ClientOptions{
		ResourceListChangedHandler: func(context.Context, *sdk.ResourceListChangedRequest) { changed <- struct{}{} },
	}).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()

	if res, _ := cs.ListResources(ctx, nil); len(res.Resources) != 0 {
		t.Fatalf("%d resources before publishing", len(res.Resources))
	}
	PublishSiteResources(ctx, srv, newSite(t, nil), "pt", nil, time.Hour)
	select {
	case <-changed:
	case <-time.After(5 * time.Second):
		t.Fatal("no list_changed notification")
	}
	res, err := cs.ListResources(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	reviewed := 0
	for _, a := range learn.Articles {
		if a.Reviewed {
			reviewed++
		}
	}
	if len(res.Resources) != len(strategy.Strategies)+reviewed {
		t.Fatalf("%d resources, want %d", len(res.Resources), len(strategy.Strategies)+reviewed)
	}
	// Titles in the daemon's language, and every listed one readable.
	if want := strategy.Localized(strategy.Strategies[0], "pt").Name; res.Resources[0].Title != want && !hasTitle(res.Resources, want) {
		t.Fatalf("pt titles missing: %q", res.Resources[0].Title)
	}
	for _, r := range res.Resources[:3] {
		got, err := cs.ReadResource(ctx, &sdk.ReadResourceParams{URI: r.URI})
		if err != nil || !strings.HasPrefix(got.Contents[0].Text, "# ") {
			t.Fatalf("%s: %v", r.URI, err)
		}
	}
}

func hasTitle(rs []*sdk.Resource, title string) bool {
	for _, r := range rs {
		if r.Title == title {
			return true
		}
	}
	return false
}

// A site that's down is retried, not given up on, and stops with ctx.
func TestPublishSiteResourcesRetriesUntilCancelled(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	srv := NewServer(Config{Version: "test", Lang: "en", Site: site.New("http://127.0.0.1:1")})
	done := make(chan struct{})
	go func() {
		PublishSiteResources(ctx, srv, site.New("http://127.0.0.1:1"), "en", nil, 20*time.Millisecond)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("PublishSiteResources didn't stop with its context")
	}
}
