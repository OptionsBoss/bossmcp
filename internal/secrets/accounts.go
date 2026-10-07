package secrets

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sync"
)

// Venues are the exchanges BOSS has adapters for (internal/exchange), in
// the order every list of accounts is shown.
var Venues = []string{"deribit", "okx", "bybit"}

// Network is testnet or mainnet. There is deliberately no default
// (PROMPT.md D4): the person adding an account has to say which one it
// is, because a key silently assumed to be testnet that is actually
// mainnet trades real money.
type Network string

const (
	Testnet Network = "testnet"
	Mainnet Network = "mainnet"
)

// Account is everything about a venue account except its credential.
type Account struct {
	Venue   string  `json:"venue"`
	Name    string  `json:"name"`
	Network Network `json:"network"`
	Label   string  `json:"label,omitempty"`
}

var (
	ErrNotFound = errors.New("account not found")
	ErrExists   = errors.New("an account with this name already exists for this venue")
)

// ValidationError names the form field a rejected account got wrong, so
// the wizard can point at it.
type ValidationError struct {
	Field  string
	Reason string
}

func (e *ValidationError) Error() string { return e.Field + ": " + e.Reason }

// Account names end up in the keychain item name ("<venue>/<name>") and
// in MCP calls, so they're kept to a plain, slash-free alphabet.
var accountName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 _.-]{0,63}$`)

func (a Account) validate() error {
	if !slices.Contains(Venues, a.Venue) {
		return &ValidationError{Field: "venue", Reason: "unknown venue"}
	}
	if !accountName.MatchString(a.Name) {
		return &ValidationError{Field: "name", Reason: "1-64 letters, digits, spaces, '.', '_' or '-'"}
	}
	if a.Network != Testnet && a.Network != Mainnet {
		return &ValidationError{Field: "network", Reason: "choose testnet or mainnet"}
	}
	return nil
}

type accountsFile struct {
	Accounts []Account `json:"accounts"`
	// Defaults maps venue to the name of its default account -- the only
	// account per venue the AI ever sees or acts through (PROMPT.md D1).
	Defaults map[string]string `json:"defaults"`
}

// Store is accounts.json plus the keychain items it indexes. One daemon
// owns it; the mutex covers concurrent MCP sessions and the wizard.
type Store struct {
	mu   sync.Mutex
	path string
	data accountsFile
}

// ConfigDir is BOSSMCP's per-user config directory (PROMPT.md §7):
// %APPDATA%\bossmcp, ~/Library/Application Support/bossmcp, or
// $XDG_CONFIG_HOME/bossmcp (~/.config/bossmcp).
func ConfigDir() (string, error) {
	d, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "bossmcp"), nil
}

// EnsureDir creates dir as 0700, tightening it if it already exists
// looser -- every file BOSSMCP keeps there is the user's alone.
func EnsureDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return os.Chmod(dir, 0o700)
}

// Open loads dir/accounts.json, or starts empty if there is none yet.
func Open(dir string) (*Store, error) {
	if err := EnsureDir(dir); err != nil {
		return nil, err
	}
	s := &Store{path: filepath.Join(dir, "accounts.json"), data: accountsFile{Defaults: map[string]string{}}}
	b, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, &s.data); err != nil {
		return nil, fmt.Errorf("%s: %w", s.path, err)
	}
	if s.data.Defaults == nil {
		s.data.Defaults = map[string]string{}
	}
	return s, nil
}

// save writes accounts.json atomically: a truncated file would be an
// index of keychain items the user can't see anymore.
func (s *Store) save() error {
	b, err := json.MarshalIndent(s.data, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomic(s.path, append(b, '\n'))
}

// writeAtomic writes path as 0600 via a temp file and rename in the same
// directory, so a crash mid-write never leaves a truncated file behind.
func writeAtomic(path string, b []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+"-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

func (s *Store) find(venue, name string) int {
	return slices.IndexFunc(s.data.Accounts, func(a Account) bool { return a.Venue == venue && a.Name == name })
}

// Accounts lists every account, in Venues order.
func (s *Store) Accounts() []Account {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := slices.Clone(s.data.Accounts)
	slices.SortStableFunc(out, func(a, b Account) int {
		return slices.Index(Venues, a.Venue) - slices.Index(Venues, b.Venue)
	})
	return out
}

// Get returns one account's metadata.
func (s *Store) Get(venue, name string) (Account, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if i := s.find(venue, name); i >= 0 {
		return s.data.Accounts[i], nil
	}
	return Account{}, ErrNotFound
}

// IsDefault reports whether venue/name is its venue's default account.
func (s *Store) IsDefault(venue, name string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.data.Defaults[venue] == name
}

// Defaults returns each venue's default account, in Venues order --
// everything the AI is allowed to know about the user's accounts.
func (s *Store) Defaults() []Account {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Account
	for _, v := range Venues {
		if name, ok := s.data.Defaults[v]; ok {
			if i := s.find(v, name); i >= 0 {
				out = append(out, s.data.Accounts[i])
			}
		}
	}
	return out
}

// Add stores c in the keychain and a under accounts.json. A venue's first
// account becomes its default: the person adding it is acting directly,
// so no consent is involved, and a venue with accounts but no default
// would be unusable from the AI side.
func (s *Store) Add(a Account, c Credential) error {
	if err := a.validate(); err != nil {
		return err
	}
	if err := c.validate(a.Venue); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.find(a.Venue, a.Name) >= 0 {
		return ErrExists
	}
	if err := setCredential(a.Venue, a.Name, c); err != nil {
		return err
	}
	s.data.Accounts = append(s.data.Accounts, a)
	_, hadDefault := s.data.Defaults[a.Venue]
	if !hadDefault {
		s.data.Defaults[a.Venue] = a.Name
	}
	if err := s.save(); err != nil {
		// Roll back both halves: a keychain item no accounts.json entry
		// points at is one the user can't see or delete from BOSSMCP.
		s.data.Accounts = s.data.Accounts[:len(s.data.Accounts)-1]
		if !hadDefault {
			delete(s.data.Defaults, a.Venue)
		}
		deleteCredential(a.Venue, a.Name)
		return err
	}
	return nil
}

// Remove deletes an account and its keychain item. Removing a venue's
// default leaves that venue with no default rather than promoting another
// account behind the user's back.
func (s *Store) Remove(venue, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.find(venue, name)
	if i < 0 {
		return ErrNotFound
	}
	if err := deleteCredential(venue, name); err != nil {
		return err
	}
	s.data.Accounts = slices.Delete(s.data.Accounts, i, i+1)
	if s.data.Defaults[venue] == name {
		delete(s.data.Defaults, venue)
	}
	return s.save()
}

// SetDefault makes venue/name its venue's default account. Whether that
// needs the user's consent is the caller's business: the wizard calls it
// directly, the account_set_default MCP tool only after consent.
func (s *Store) SetDefault(venue, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.find(venue, name) < 0 {
		return ErrNotFound
	}
	prev, had := s.data.Defaults[venue]
	s.data.Defaults[venue] = name
	if err := s.save(); err != nil {
		if had {
			s.data.Defaults[venue] = prev
		} else {
			delete(s.data.Defaults, venue)
		}
		return err
	}
	return nil
}
