package mcp

import (
	"context"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestPrompts(t *testing.T) {
	cs := connectClient(t, "en")
	ctx := context.Background()
	list, err := cs.ListPrompts(ctx, nil)
	if err != nil || len(list.Prompts) != 4 {
		t.Fatalf("prompts = %v, %v", list, err)
	}
	get := func(name string, args map[string]string) (string, error) {
		r, err := cs.GetPrompt(ctx, &sdk.GetPromptParams{Name: name, Arguments: args})
		if err != nil {
			return "", err
		}
		return r.Messages[0].Content.(*sdk.TextContent).Text, nil
	}

	txt, err := get("plan_strategy_orders", map[string]string{"strategy": "bull call spread", "currency": "eth", "size": "0.1"})
	if err != nil {
		t.Fatal(err)
	}
	// The order-placing recipe must carry the conduct rules, not just steps.
	for _, want := range []string{`"bull call spread" on deribit ETH`, "size 0.1", "bossmcp_status", "market_get_chain", "paper_analyze", "trumae_page_url",
		"Wait for my explicit go-ahead", "venue_place_orders", "nothing was sent", "Don't retry, continue or undo"} {
		if !strings.Contains(txt, want) {
			t.Errorf("plan_strategy_orders lacks %q:\n%s", want, txt)
		}
	}
	txt, _ = get("review_account", nil)
	if !strings.Contains(txt, "deribit") || !strings.Contains(txt, "Read only") {
		t.Errorf("review_account:\n%s", txt)
	}
	txt, _ = get("explain_strategy", map[string]string{"strategy": "long straddle", "lang": "pt"})
	if !strings.Contains(txt, `lang="pt"`) || !strings.Contains(txt, "do not call any venue_*") {
		t.Errorf("explain_strategy:\n%s", txt)
	}

	txt, err = get("find_opportunities", map[string]string{"direction": "neutral", "currency": "btc", "max_dte": "14"})
	if err != nil || !strings.Contains(txt, "direction=neutral, currency=BTC, max_dte=14") || !strings.Contains(txt, "market_scan") ||
		!strings.Contains(txt, "Do not place any order") {
		t.Errorf("find_opportunities: %v\n%s", err, txt)
	}
	for name, args := range map[string]map[string]string{
		"find_opportunities":   {"direction": "sideways"},
		"explain_strategy":     {},
		"review_account":       {"venue": "binance"},
		"plan_strategy_orders": {"strategy": "x", "lang": "fr"},
	} {
		if _, err := get(name, args); err == nil {
			t.Errorf("%s %v accepted", name, args)
		}
	}
}
