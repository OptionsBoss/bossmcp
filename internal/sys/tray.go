// Package sys holds BOSSMCP's OS-integration pieces: the system tray and
// login auto-start (PROMPT.md D9). Each platform gets its own build-tagged
// backend -- Linux and macOS so far -- and every other GOOS returns
// ErrUnsupported rather than half-working.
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
	// LabelFunc, when set, replaces Label and is asked again every time
	// the host redraws the menu (see TrayConfig.Refresh).
	LabelFunc func() string
	// Checked, when set, makes the item a checkbox showing its result.
	Checked func() bool
	// OnClick runs on its own goroutine, never on the D-Bus dispatch
	// goroutine or AppKit's main thread, so it may block (open a window
	// and wait for it) or cancel the context RunTray is waiting on.
	OnClick func()
}

// TrayConfig describes the tray icon. Icons may hold several sizes of the
// same image; the tray host picks whichever fits its panel best.
type TrayConfig struct {
	ID    string
	Title string
	Icons []image.Image
	Menu  []MenuItem
	// Refresh tells the tray a label or checkbox changed, so the host
	// redraws the menu.
	Refresh <-chan struct{}
	// OnReady, when set, is called once the tray is up. Where
	// TrayNeedsMainThread, windows may only be opened after it.
	OnReady func()
}
