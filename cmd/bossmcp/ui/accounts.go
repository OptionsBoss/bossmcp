package ui

import (
	"context"
	_ "embed"
	"errors"
	"log/slog"

	"github.com/crgimenes/glaze"

	"github.com/trumae/goboss/bossmcp/internal/secrets"
)

//go:embed accounts.html
var accountsHTML string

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
	return u.show(ctx, "accounts", "BOSSMCP — Contas", 760, 640, accountsBuild(store))
}

func accountsBuild(store *secrets.Store) func(glaze.WebView) error {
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
					return friendly(err)
				}
				slog.Info("account added", "venue", a.Venue, "name", a.Name, "network", a.Network)
				return nil
			},
			"bossRemove": func(venue, name string) error {
				if err := store.Remove(venue, name); err != nil {
					return friendly(err)
				}
				slog.Info("account removed", "venue", venue, "name", name)
				return nil
			},
			"bossSetDefault": func(venue, name string) error {
				if err := store.SetDefault(venue, name); err != nil {
					return friendly(err)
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
		w.SetHtml(accountsHTML)
		return nil
	}
}

var fieldNames = map[string]string{
	"venue": "Corretora", "name": "Nome", "network": "Rede",
	"api_key": "API key", "secret": "Secret", "passphrase": "Passphrase",
}

var reasons = map[string]string{
	"required":                  "obrigatório",
	"required for OKX":          "obrigatório na OKX",
	"unknown venue":             "corretora desconhecida",
	"choose testnet or mainnet": "escolha testnet ou mainnet",
	"1-64 letters, digits, spaces, '.', '_' or '-'": "1 a 64 letras, dígitos, espaços, '.', '_' ou '-'",
}

// friendly turns a store error into the message the wizard shows. It
// never includes form values -- in particular never a credential.
func friendly(err error) error {
	var ve *secrets.ValidationError
	switch {
	case errors.As(err, &ve):
		r := reasons[ve.Reason]
		if r == "" {
			r = ve.Reason
		}
		return errors.New(fieldNames[ve.Field] + ": " + r)
	case errors.Is(err, secrets.ErrExists):
		return errors.New("Já existe uma conta com esse nome nessa corretora.")
	case errors.Is(err, secrets.ErrNotFound):
		return errors.New("Conta não encontrada.")
	default:
		return errors.New("Não foi possível concluir: " + err.Error())
	}
}
