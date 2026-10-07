package secrets

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// Prefs is prefs.json (PROMPT.md §7): what the person set from the tray
// or by hand, kept across restarts. A zero field means "not set" -- the
// daemon's default applies -- and a command-line flag given explicitly
// wins over both.
type Prefs struct {
	// Lang is BOSSMCP's UI language and the default for content answers.
	Lang string `json:"lang,omitempty"`
	// Autostart is nil until decided: PROMPT.md D9 turns it on by default
	// on first run, then whatever the tray toggle says.
	Autostart *bool `json:"autostart,omitempty"`
	// ConsentTimeoutSeconds is how long a consent prompt waits (D8).
	ConsentTimeoutSeconds int `json:"consent_timeout_seconds,omitempty"`
	// PauseMinutes is how long "Pausar IA" lasts (D7).
	PauseMinutes int `json:"pause_minutes,omitempty"`
}

func prefsPath(dir string) string { return filepath.Join(dir, "prefs.json") }

// LoadPrefs reads dir/prefs.json; a missing file is empty Prefs.
func LoadPrefs(dir string) (Prefs, error) {
	var p Prefs
	b, err := os.ReadFile(prefsPath(dir))
	if errors.Is(err, os.ErrNotExist) {
		return p, nil
	}
	if err != nil {
		return p, err
	}
	if err := json.Unmarshal(b, &p); err != nil {
		return p, fmt.Errorf("%s: %w", prefsPath(dir), err)
	}
	return p, nil
}

// SavePrefs writes dir/prefs.json (0600, atomically).
func SavePrefs(dir string, p Prefs) error {
	if err := EnsureDir(dir); err != nil {
		return err
	}
	b, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomic(prefsPath(dir), append(b, '\n'))
}

// PrefsExist reports whether dir/prefs.json exists -- i.e. whether
// BOSSMCP has run here before.
func PrefsExist(dir string) bool {
	_, err := os.Stat(prefsPath(dir))
	return err == nil
}
