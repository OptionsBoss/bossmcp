package secrets

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPrefsRoundTrip(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "cfg")
	p, err := LoadPrefs(dir)
	if err != nil || p.Autostart != nil || p.Lang != "" {
		t.Fatalf("missing prefs = %+v, %v; want empty", p, err)
	}
	on := true
	want := Prefs{Lang: "pt", Autostart: &on, ConsentTimeoutSeconds: 45, PauseMinutes: 15}
	if err := SavePrefs(dir, want); err != nil {
		t.Fatal(err)
	}
	got, err := LoadPrefs(dir)
	if err != nil || got.Lang != "pt" || got.Autostart == nil || !*got.Autostart || got.ConsentTimeoutSeconds != 45 || got.PauseMinutes != 15 {
		t.Fatalf("got %+v, %v", got, err)
	}
	if fi, _ := os.Stat(filepath.Join(dir, "prefs.json")); fi.Mode().Perm() != 0o600 {
		t.Fatalf("prefs.json mode %v", fi.Mode().Perm())
	}
}
