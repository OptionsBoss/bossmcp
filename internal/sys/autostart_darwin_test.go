//go:build darwin

package sys

import (
	"encoding/xml"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAutostartLaunchAgent(t *testing.T) {
	dir := t.TempDir()
	home = func() (string, error) { return dir, nil }
	t.Cleanup(func() { home = os.UserHomeDir })

	exe := "/Applications/Boss & Co/bossmcp"
	if err := SetAutostart(true, exe); err != nil {
		t.Fatal(err)
	}
	if !AutostartEnabled() {
		t.Fatal("agent not found after enabling")
	}
	path, _ := autostartPath()
	if want := filepath.Join(dir, "Library", "LaunchAgents", "tech.trumae.bossmcp.plist"); path != want {
		t.Fatalf("path %s, want %s", path, want)
	}
	b, _ := os.ReadFile(path)
	if !strings.Contains(string(b), "<string>/Applications/Boss &amp; Co/bossmcp</string>") ||
		!strings.Contains(string(b), "<key>RunAtLoad</key>") {
		t.Fatalf("plist:\n%s", b)
	}
	// Well-formed XML all the way through, or launchd ignores it.
	d := xml.NewDecoder(strings.NewReader(string(b)))
	for {
		if _, err := d.Token(); err != nil {
			if err.Error() != "EOF" {
				t.Fatalf("plist is not well-formed: %v", err)
			}
			break
		}
	}

	if err := SetAutostart(false, exe); err != nil || AutostartEnabled() {
		t.Fatalf("disable: %v, still enabled %v", err, AutostartEnabled())
	}
	if err := SetAutostart(false, exe); err != nil {
		t.Fatalf("disabling twice: %v", err)
	}
	if err := SetAutostart(true, filepath.Join(os.TempDir(), "go-build123", "bossmcp")); !errors.Is(err, ErrTemporaryBinary) {
		t.Fatalf("go-run binary: %v", err)
	}
}

// os.Executable reports /private/var/folders/... for a `go run` binary
// while $TMPDIR says /var/folders/...: the check must see through that.
func TestIsTemporaryResolvesSymlinks(t *testing.T) {
	exe, err := os.Executable() // this test binary, built in $TMPDIR
	if err != nil {
		t.Fatal(err)
	}
	if !isTemporary(exe) {
		t.Fatalf("test binary %s not seen as temporary (TMPDIR %s)", exe, os.TempDir())
	}
	if isTemporary("/Applications/BOSSMCP.app/Contents/MacOS/bossmcp") {
		t.Fatal("an installed binary seen as temporary")
	}
}
