package ui

import (
	"context"
	"errors"
	"log/slog"

	"github.com/crgimenes/glaze"

	"github.com/trumae/goboss/bossmcp/internal/secrets"
	"github.com/trumae/goboss/bossmcp/internal/text"
)

// accountView is what the wizard page gets back about an account: the
// metadata, never the credential.
type accountView struct {
	Venue   string `json:"venue"`
	Name    string `json:"name"`
	Network string `json:"network"`
	Label   string `json:"label"`
	Default bool   `json:"default"`
}

type addForm struct {
	Venue      string `json:"venue"`
	Name       string `json:"name"`
	Network    string `json:"network"`
	Label      string `json:"label"`
	APIKey     string `json:"apiKey"`
	Secret     string `json:"secret"`
	Passphrase string `json:"passphrase"`
}

// OpenAccounts shows the accounts wizard: add, remove and pick the default
// account per venue. The person at the keyboard is acting directly here,
// so none of it goes through the consent gate -- that gate is for what
// the AI asks for.
func (u *UI) OpenAccounts(ctx context.Context, store *secrets.Store) error {
	return u.show(ctx, "accounts", text.T(u.lang, "acc.title"), 760, 640, u.accountsBuild(store))
}

func (u *UI) accountsBuild(store *secrets.Store) func(glaze.WebView) error {
	return func(w glaze.WebView) error {
		binds := map[string]any{
			"bossList": func() ([]accountView, error) {
				var out []accountView
				for _, a := range store.Accounts() {
					out = append(out, accountView{
						Venue: a.Venue, Name: a.Name, Network: string(a.Network), Label: a.Label,
						Default: store.IsDefault(a.Venue, a.Name),
					})
				}
				return out, nil
			},
			"bossAdd": func(f addForm) error {
				a := secrets.Account{Venue: f.Venue, Name: f.Name, Network: secrets.Network(f.Network), Label: f.Label}
				err := store.Add(a, secrets.Credential{APIKey: f.APIKey, Secret: f.Secret, Passphrase: f.Passphrase})
				if err != nil {
					return u.friendly(err)
				}
				slog.Info("account added", "venue", a.Venue, "name", a.Name, "network", a.Network)
				return nil
			},
			"bossRemove": func(venue, name string) error {
				if err := store.Remove(venue, name); err != nil {
					return u.friendly(err)
				}
				slog.Info("account removed", "venue", venue, "name", name)
				return nil
			},
			"bossSetDefault": func(venue, name string) error {
				if err := store.SetDefault(venue, name); err != nil {
					return u.friendly(err)
				}
				slog.Info("default account changed", "venue", venue, "name", name, "by", "user")
				return nil
			},
		}
		for name, f := range binds {
			if err := w.Bind(name, f); err != nil {
				return err
			}
		}
		html, err := u.page("accounts.html", map[string]any{})
		if err != nil {
			return err
		}
		w.SetHtml(html)
		return nil
	}
}

// reasonKeys maps secrets.ValidationError reasons to catalog keys.
var reasonKeys = map[string]string{
	"required":                  "reason.required",
	"required for OKX":          "reason.okx",
	"unknown venue":             "reason.venue",
	"choose testnet or mainnet": "reason.network",
	"1-64 letters, digits, spaces, '.', '_' or '-'": "reason.name",
}

// friendly turns a store error into the message the wizard shows. It
// never includes form values -- in particular never a credential.
func (u *UI) friendly(err error) error {
	var ve *secrets.ValidationError
	switch {
	case errors.As(err, &ve):
		reason := ve.Reason
		if key, ok := reasonKeys[ve.Reason]; ok {
			reason = text.T(u.lang, key)
		}
		return errors.New(text.T(u.lang, "field."+ve.Field) + ": " + reason)
	case errors.Is(err, secrets.ErrExists):
		return errors.New(text.T(u.lang, "acc.exists"))
	case errors.Is(err, secrets.ErrNotFound):
		return errors.New(text.T(u.lang, "acc.notFound"))
	default:
		return errors.New(text.F(u.lang, "acc.failed", err.Error()))
	}
}
