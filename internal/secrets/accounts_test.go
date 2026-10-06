package secrets

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zalando/go-keyring"
)

// Every test uses go-keyring's in-memory mock: a test must never write to
// the developer's real keychain.
func newStore(t *testing.T) (*Store, string) {
	t.Helper()
	keyring.MockInit()
	dir := filepath.Join(t.TempDir(), "bossmcp")
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	return s, dir
}

var cred = Credential{APIKey: "AKEY-sentinel-123", Secret: "SECRET-sentinel-456"}

func TestAddStoresCredentialOnlyInKeychain(t *testing.T) {
	s, dir := newStore(t)
	a := Account{Venue: "deribit", Name: "main", Network: Testnet, Label: "paper"}
	if err := s.Add(a, cred); err != nil {
		t.Fatal(err)
	}
	got, err := GetCredential("deribit", "main")
	if err != nil || got != cred {
		t.Fatalf("GetCredential = %v, %v", got.APIKey == cred.APIKey, err)
	}

	b, err := os.ReadFile(filepath.Join(dir, "accounts.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), cred.APIKey) || strings.Contains(string(b), cred.Secret) {
		t.Fatalf("accounts.json contains the credential:\n%s", b)
	}
	for _, p := range []string{dir, filepath.Join(dir, "accounts.json")} {
		fi, _ := os.Stat(p)
		want := os.FileMode(0o600)
		if fi.IsDir() {
			want = 0o700
		}
		if fi.Mode().Perm() != want {
			t.Errorf("%s mode %v, want %v", p, fi.Mode().Perm(), want)
		}
	}

	// Persists across a reopen.
	s2, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if acc, err := s2.Get("deribit", "main"); err != nil || acc != a {
		t.Fatalf("reopened Get = %+v, %v", acc, err)
	}
}

func TestFirstAccountPerVenueIsDefault(t *testing.T) {
	s, _ := newStore(t)
	must(t, s.Add(Account{Venue: "deribit", Name: "a", Network: Testnet}, cred))
	must(t, s.Add(Account{Venue: "deribit", Name: "b", Network: Mainnet}, cred))
	must(t, s.Add(Account{Venue: "bybit", Name: "c", Network: Testnet}, cred))
	d := s.Defaults()
	if len(d) != 2 || d[0].Name != "a" || d[1].Name != "c" {
		t.Fatalf("defaults = %+v, want deribit/a then bybit/c", d)
	}
	must(t, s.SetDefault("deribit", "b"))
	if !s.IsDefault("deribit", "b") || s.IsDefault("deribit", "a") {
		t.Fatal("SetDefault didn't move the default")
	}
	if err := s.SetDefault("deribit", "zzz"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("SetDefault unknown = %v", err)
	}
}

func TestRemoveDefaultLeavesVenueWithoutOne(t *testing.T) {
	s, _ := newStore(t)
	must(t, s.Add(Account{Venue: "okx", Name: "a", Network: Testnet}, Credential{APIKey: "k", Secret: "s", Passphrase: "p"}))
	must(t, s.Add(Account{Venue: "okx", Name: "b", Network: Testnet}, Credential{APIKey: "k", Secret: "s", Passphrase: "p"}))
	must(t, s.Remove("okx", "a"))
	if len(s.Defaults()) != 0 {
		t.Fatalf("defaults after removing the default = %+v, want none", s.Defaults())
	}
	if _, err := GetCredential("okx", "a"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("credential survived Remove: %v", err)
	}
}

func TestValidation(t *testing.T) {
	s, _ := newStore(t)
	cases := []struct {
		a     Account
		c     Credential
		field string
	}{
		{Account{Venue: "binance", Name: "x", Network: Testnet}, cred, "venue"},
		{Account{Venue: "deribit", Name: "a/b", Network: Testnet}, cred, "name"},
		{Account{Venue: "deribit", Name: "", Network: Testnet}, cred, "name"},
		// PROMPT.md D4: no default network.
		{Account{Venue: "deribit", Name: "x"}, cred, "network"},
		{Account{Venue: "deribit", Name: "x", Network: Testnet}, Credential{Secret: "s"}, "api_key"},
		{Account{Venue: "okx", Name: "x", Network: Testnet}, cred, "passphrase"},
	}
	for _, c := range cases {
		var ve *ValidationError
		if err := s.Add(c.a, c.c); !errors.As(err, &ve) || ve.Field != c.field {
			t.Errorf("Add(%+v) = %v, want a %s validation error", c.a, err, c.field)
		}
	}
	must(t, s.Add(Account{Venue: "deribit", Name: "x", Network: Testnet}, cred))
	if err := s.Add(Account{Venue: "deribit", Name: "x", Network: Mainnet}, cred); !errors.Is(err, ErrExists) {
		t.Fatalf("duplicate Add = %v", err)
	}
}

func TestKeychainFailureLeavesNoAccount(t *testing.T) {
	s, _ := newStore(t)
	keyring.MockInitWithError(errors.New("keychain locked"))
	if err := s.Add(Account{Venue: "deribit", Name: "x", Network: Testnet}, cred); err == nil {
		t.Fatal("Add succeeded with a failing keychain")
	}
	if len(s.Accounts()) != 0 || len(s.Defaults()) != 0 {
		t.Fatal("metadata recorded for an account whose credential wasn't stored")
	}
}

func TestCredentialNeverFormats(t *testing.T) {
	var buf strings.Builder
	slog.New(slog.NewTextHandler(&buf, nil)).Info("x", "cred", cred)
	for _, s := range []string{fmt.Sprint(cred), fmt.Sprintf("%v %+v %#v %s", cred, cred, cred, cred), buf.String()} {
		if strings.Contains(s, "sentinel") {
			t.Fatalf("credential leaked through formatting: %s", s)
		}
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
