// Package sys holds BOSSMCP's OS-integration pieces that have no
// equivalent in the root goboss module: the system tray today, login
// auto-start later (PROMPT.md D9). Each platform gets its own build-tagged
// backend; v0.1 ships Linux only (PROMPT.md §0), so every other GOOS
// returns ErrUnsupported rather than half-working.
package sys

import (
	"errors"
	"image"
)

// ErrUnsupported is returned by RunTray on a platform with no tray
// backend yet. The caller is expected to keep running without a tray
// (the MCP daemon is still useful) rather than exit.
var ErrUnsupported = errors.New("sys: system tray not supported on this platform")

// MenuItem is one entry of the tray's context menu.
type MenuItem struct {
	Label string
	// OnClick runs on its own goroutine, never on the D-Bus dispatch
	// goroutine, so it may block or cancel the context RunTray is
	// waiting on without deadlocking the bus connection.
	OnClick func()
}

// TrayConfig describes the tray icon. Icons may hold several sizes of the
// same image; the tray host picks whichever fits its panel best.
type TrayConfig struct {
	ID    string
	Title string
	Icons []image.Image
	Menu  []MenuItem
}
