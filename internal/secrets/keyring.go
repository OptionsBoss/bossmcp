// Package secrets holds BOSSMCP's venue accounts: the API credentials,
// which live only in the OS keychain (PROMPT.md D1, item 10 of §2), and
// the non-secret metadata about them (name, venue, testnet/mainnet, which
// one is the default), which lives in accounts.json.
//
// The split is the point: nothing that touches accounts.json, the audit
// log, an MCP response or a log line ever has a credential in hand. Only
// GetCredential returns one, and only an authenticated venue client
// (phase 4) has a reason to call it.
package secrets

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"

	"github.com/zalando/go-keyring"
)

// keyringService is the service name every BOSSMCP credential is filed
// under in the OS keychain (Secret Service on Linux, Keychain on macOS,
// Credential Manager on Windows); the item's user is "<venue>/<account>".
const keyringService = "bossmcp"

// Credential is one venue API key. OKX also issues a passphrase with
// every key and rejects requests without it; Deribit and Bybit have none.
type Credential struct {
	APIKey     string `json:"api_key"`
	Secret     string `json:"secret"`
	Passphrase string `json:"passphrase,omitempty"`
}

// String, GoString and LogValue all redact, so a Credential that ends up
// in a fmt verb or a slog attribute by mistake prints nothing secret.
func (Credential) String() string       { return "Credential{redacted}" }
func (Credential) GoString() string     { return "secrets.Credential{redacted}" }
func (Credential) LogValue() slog.Value { return slog.StringValue("redacted") }

func (c Credential) validate(venue string) error {
	if c.APIKey == "" {
		return &ValidationError{Field: "api_key", Reason: "required"}
	}
	if c.Secret == "" {
		return &ValidationError{Field: "secret", Reason: "required"}
	}
	if venue == "okx" && c.Passphrase == "" {
		return &ValidationError{Field: "passphrase", Reason: "required for OKX"}
	}
	return nil
}

func keyringUser(venue, name string) string { return venue + "/" + name }

func setCredential(venue, name string, c Credential) error {
	b, err := json.Marshal(c)
	if err != nil {
		return err
	}
	if err := keyring.Set(keyringService, keyringUser(venue, name), string(b)); err != nil {
		// Never wrap with the value; go-keyring's errors don't carry it.
		return fmt.Errorf("storing credential in the OS keychain: %w", err)
	}
	return nil
}

// GetCredential reads an account's credential from the OS keychain.
func GetCredential(venue, name string) (Credential, error) {
	s, err := keyring.Get(keyringService, keyringUser(venue, name))
	if errors.Is(err, keyring.ErrNotFound) {
		return Credential{}, ErrNotFound
	}
	if err != nil {
		return Credential{}, fmt.Errorf("reading credential from the OS keychain: %w", err)
	}
	var c Credential
	if err := json.Unmarshal([]byte(s), &c); err != nil {
		return Credential{}, errors.New("keychain item for this account is not a BOSSMCP credential")
	}
	return c, nil
}

func deleteCredential(venue, name string) error {
	err := keyring.Delete(keyringService, keyringUser(venue, name))
	if err != nil && !errors.Is(err, keyring.ErrNotFound) {
		return fmt.Errorf("removing credential from the OS keychain: %w", err)
	}
	return nil
}
