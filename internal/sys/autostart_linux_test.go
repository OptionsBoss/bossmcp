//go:build linux

package sys

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAutostartEntry(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	exe := "/opt/boss mcp/bossmcp"
	if err := SetAutostart(true, exe); err != nil {
		t.Fatal(err)
	}
	if !AutostartEnabled() {
		t.Fatal("entry not found after enabling")
	}
	path, _ := autostartPath()
	b, _ := os.ReadFile(path)
	if !strings.Contains(string(b), `Exec="/opt/boss mcp/bossmcp"`) || !strings.Contains(string(b), "Type=Application") {
		t.Fatalf("entry:\n%s", b)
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

func TestDesktopQuote(t *testing.T) {
	if got := desktopQuote(`/a"b$c`); got != `"/a\\"b\\$c"` {
		t.Fatalf("got %s", got)
	}
}
