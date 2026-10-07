package mcp

import (
	"context"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/trumae/goboss/bossmcp/internal/secrets"
	"github.com/trumae/goboss/bossmcp/internal/venue"
)

// bossmcp_status lets the agent see BOSSMCP's own state up front -- what
// it can trade, through which accounts, under which limits -- instead of
// discovering each by a failed call that also lands in the user's history.

type statusVenue struct {
	Venue            string      `json:"venue"`
	TradingSupported bool        `json:"trading_supported"`
	DefaultAccount   *accountOut `json:"default_account,omitempty" jsonschema:"the only account the AI acts through on this venue; absent if none is set up"`
}

type statusOut struct {
	Version               string        `json:"version"`
	Language              string        `json:"language" jsonschema:"default language of content answers and of the user's prompts"`
	OrdersAllowedOn       []string      `json:"orders_allowed_on" jsonschema:"networks venue order tools may act on; reads work on both"`
	ConsentTimeoutSeconds int           `json:"consent_timeout_seconds" jsonschema:"how long the user has to approve an action before it counts as a no"`
	OrderTypes            []string      `json:"order_types"`
	Venues                []statusVenue `json:"venues"`
	SiteURL               string        `json:"site_url"`
	SiteReachable         bool          `json:"site_reachable" jsonschema:"content and market tools need the site; account and order tools don't"`
	SiteError             string        `json:"site_error,omitempty"`
}

func addStatusTool(s *sdk.Server, cfg Config, env *toolEnv) {
	addTool(s, env, &sdk.Tool{Name: "bossmcp_status", Annotations: &sdk.ToolAnnotations{ReadOnlyHint: true},
		Description: "BOSSMCP's current capabilities and limits: which venues it can trade on and through which default account, which networks orders may go to, the consent timeout, and whether the BOSS site is reachable. Call it first when planning anything that trades."},
		func(ctx context.Context, _ *sdk.CallToolRequest, _ struct{}) (*sdk.CallToolResult, statusOut, error) {
			out := statusOut{
				Version: cfg.Version, Language: cfg.Lang, OrdersAllowedOn: []string{"testnet"},
				OrderTypes: []string{"limit"}, Venues: []statusVenue{},
			}
			if cfg.Trading != nil && cfg.Trading.AllowMainnetOrders {
				out.OrdersAllowedOn = append(out.OrdersAllowedOn, "mainnet")
			}
			timeout := DefaultConsentTimeout
			if cfg.Consent != nil && cfg.Consent.Timeout > 0 {
				timeout = cfg.Consent.Timeout
			}
			out.ConsentTimeoutSeconds = int(timeout / time.Second)

			defaults := map[string]secrets.Account{}
			if cfg.Accounts != nil {
				for _, a := range cfg.Accounts.Defaults() {
					defaults[a.Venue] = a
				}
			}
			for _, v := range secrets.Venues {
				sv := statusVenue{Venue: v, TradingSupported: venue.TradingSupported(v)}
				if a, ok := defaults[v]; ok {
					sv.DefaultAccount = &accountOut{Venue: a.Venue, AccountName: a.Name, Network: string(a.Network)}
				}
				out.Venues = append(out.Venues, sv)
			}

			if cfg.Site != nil {
				out.SiteURL = cfg.Site.URL()
				pctx, cancel := context.WithTimeout(ctx, 3*time.Second)
				defer cancel()
				if _, err := cfg.Site.Markets(pctx); err != nil {
					out.SiteError = siteErr(err).Error()
				} else {
					out.SiteReachable = true
				}
			}
			return nil, out, nil
		})
}
