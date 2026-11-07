package secrets

import (
	"errors"
	"fmt"
	"strings"

	"github.com/zalando/go-keyring"
)

// The BOSS pass -- the subscription token the site's /api/v2 accepts --
// lives in the OS keychain like a venue credential: it is a bearer
// token, whoever holds it uses the subscription. It never goes to a
// file, a flag, a log, an audit line or a tool result.

// passUser is the keychain item's user under keyringService. It can't
// collide with an account item ("<venue>/<name>" always has a slash).
const passUser = "boss-pass"

// ErrNoPass: no pass was ever set.
var ErrNoPass = errors.New("no BOSS pass set")

// SetPass stores a pass after a format check (the site verifies the rest).
func SetPass(token string) error {
	token = strings.TrimSpace(token)
	if !strings.HasPrefix(token, "v4.public.") || len(token) > 2048 || strings.ContainsAny(token, " \t\r\n") {
		return &ValidationError{Field: "pass", Reason: "not a BOSS pass (it starts with v4.public.)"}
	}
	if err := keyring.Set(keyringService, passUser, token); err != nil {
		return fmt.Errorf("storing the pass in the OS keychain: %w", err)
	}
	return nil
}

// GetPass reads the pass, or ErrNoPass.
func GetPass() (string, error) {
	s, err := keyring.Get(keyringService, passUser)
	if errors.Is(err, keyring.ErrNotFound) {
		return "", ErrNoPass
	}
	if err != nil {
		return "", fmt.Errorf("reading the pass from the OS keychain: %w", err)
	}
	return s, nil
}

// ClearPass removes it (no error if there was none).
func ClearPass() error {
	if err := keyring.Delete(keyringService, passUser); err != nil && !errors.Is(err, keyring.ErrNotFound) {
		return fmt.Errorf("removing the pass from the OS keychain: %w", err)
	}
	return nil
}
