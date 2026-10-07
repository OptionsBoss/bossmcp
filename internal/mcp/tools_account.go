package mcp

import (
	"context"
	"errors"
	"slices"

	"github.com/google/jsonschema-go/jsonschema"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/trumae/goboss/bossmcp/internal/secrets"
	"github.com/trumae/goboss/bossmcp/internal/text"
)

// Account tools (PROMPT.md §5.2/§5.3, D1). The AI sees exactly one
// account per venue -- the default -- by name and network, never a
// credential, never the list of other accounts. Switching the default is
// a state change and goes through consent.

type accountOut struct {
	Venue       string `json:"venue"`
	AccountName string `json:"account_name"`
	Network     string `json:"network" jsonschema:"testnet or mainnet; mainnet trades real money"`
}

type listAccountsOut struct {
	Accounts []accountOut `json:"accounts"`
}

type setDefaultIn struct {
	Venue       string `json:"venue" jsonschema:"deribit, okx or bybit"`
	AccountName string `json:"account_name" jsonschema:"name of an account the user configured in BOSSMCP"`
}

type setDefaultOut struct {
	accountOut
	Changed bool `json:"changed" jsonschema:"false when the account already was the default (nothing was asked or changed)"`
}

var venueNames = map[string]string{"deribit": "Deribit", "okx": "OKX", "bybit": "Bybit"}

func addAccountTools(s *sdk.Server, accounts *secrets.Store, consent *Consent, env *toolEnv) {
	addTool(s, env, &sdk.Tool{
		Name:        "account_list_accounts",
		Description: "List the account BOSSMCP will use on each venue (the user's default per venue), with whether it is testnet or mainnet. Never returns credentials.",
		Annotations: &sdk.ToolAnnotations{ReadOnlyHint: true},
	}, func(context.Context, *sdk.CallToolRequest, struct{}) (*sdk.CallToolResult, listAccountsOut, error) {
		out := listAccountsOut{Accounts: []accountOut{}}
		for _, acc := range accounts.Defaults() {
			out.Accounts = append(out.Accounts, accountOut{Venue: acc.Venue, AccountName: acc.Name, Network: string(acc.Network)})
		}
		return nil, out, nil
	})

	addTool(s, env, &sdk.Tool{
		Name:        "account_set_default",
		InputSchema: schemaFor[setDefaultIn](map[string]func(*jsonschema.Schema){"venue": oneOf(secrets.Venues...)}),
		Description: "Ask the user to make another of their configured accounts the default on a venue. The user approves or rejects it in a desktop notification; nothing changes without approval.",
		Annotations: &sdk.ToolAnnotations{IdempotentHint: true, DestructiveHint: ptr(false)},
	}, func(ctx context.Context, _ *sdk.CallToolRequest, in setDefaultIn) (*sdk.CallToolResult, setDefaultOut, error) {
		if !slices.Contains(secrets.Venues, in.Venue) {
			return nil, setDefaultOut{}, invalidArgument("unknown venue %q: use deribit, okx or bybit", in.Venue)
		}
		// An unknown name is reported without bothering the user. That
		// lets the AI probe for account names, which D1 hides from it;
		// accepted, since a name is not a credential and the alternative
		// is a consent prompt for an action that can't happen.
		acc, err := accounts.Get(in.Venue, in.AccountName)
		if errors.Is(err, secrets.ErrNotFound) {
			return nil, setDefaultOut{}, notFound("no %s account named %q is configured in BOSSMCP", venueNames[in.Venue], in.AccountName)
		}
		if err != nil {
			return nil, setDefaultOut{}, err
		}
		out := setDefaultOut{accountOut: accountOut{Venue: acc.Venue, AccountName: acc.Name, Network: string(acc.Network)}}
		if accounts.IsDefault(acc.Venue, acc.Name) {
			return nil, out, nil
		}

		d, id := consent.Ask(ctx, Prompt{Title: text.T(consent.Lang, "setDefault.title"), Body: setDefaultBody(consent.Lang, acc)})
		recordConsent(ctx, d, id)
		if d != DecisionApproved {
			return nil, setDefaultOut{}, decisionError(d)
		}
		if err := accounts.SetDefault(acc.Venue, acc.Name); err != nil {
			// Removed in the wizard while the prompt was up.
			if errors.Is(err, secrets.ErrNotFound) {
				return nil, setDefaultOut{}, notFound("the account was removed before the change could be made")
			}
			return nil, setDefaultOut{}, err
		}
		out.Changed = true
		return nil, out, nil
	})
}

func setDefaultBody(lang string, acc secrets.Account) string {
	return text.F(lang, "setDefault.body", acc.Name, networkLabel(lang, acc.Network), venueNames[acc.Venue])
}

func ptr[T any](v T) *T { return &v }
