package main

import (
	"errors"
	"log/slog"
	"os"
	"sync"

	"github.com/trumae/goboss/bossmcp/internal/secrets"
	"github.com/trumae/goboss/bossmcp/internal/sys"
)

// autostart keeps the login entry and prefs.json's Autostart in step.
type autostart struct {
	mu     sync.Mutex
	dir    string
	prefs  *secrets.Prefs
	exe    string
	redraw func()
}

// newAutostart applies PROMPT.md D9 at startup: autostart is on unless
// the person turned it off. A first run turns it on and records that; a
// later run rewrites the entry so it follows the binary if it moved. A
// binary that can't be autostarted (`go run`, an unsupported OS) leaves
// the choice undecided for a real install to make.
func newAutostart(dir string, prefs *secrets.Prefs, redraw func()) *autostart {
	a := &autostart{dir: dir, prefs: prefs, redraw: redraw}
	exe, err := os.Executable()
	if err != nil {
		slog.Warn("autostart: can't locate own executable", "err", err)
		return a
	}
	a.exe = exe
	want := prefs.Autostart == nil || *prefs.Autostart
	err = sys.SetAutostart(want, exe)
	switch {
	case errors.Is(err, sys.ErrTemporaryBinary), errors.Is(err, sys.ErrUnsupported):
		slog.Info("autostart not set up for this binary", "reason", err)
	case err != nil:
		slog.Warn("autostart", "err", err)
	case prefs.Autostart == nil:
		a.save(true)
	}
	return a
}

func (a *autostart) enabled() bool { return sys.AutostartEnabled() }

func (a *autostart) toggle() {
	a.mu.Lock()
	defer a.mu.Unlock()
	want := !sys.AutostartEnabled()
	if err := sys.SetAutostart(want, a.exe); err != nil {
		slog.Error("autostart", "err", err)
		return
	}
	a.save(want)
	a.redraw()
}

func (a *autostart) save(on bool) {
	a.prefs.Autostart = &on
	if err := secrets.SavePrefs(a.dir, *a.prefs); err != nil {
		slog.Error("saving prefs.json", "err", err)
	}
}
