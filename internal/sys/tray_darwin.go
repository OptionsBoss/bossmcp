//go:build darwin

package sys

import (
	"bytes"
	"context"
	"image"
	"image/png"

	"github.com/crgimenes/glaze/menu"
	"github.com/crgimenes/native/tray"
)

// TrayNeedsMainThread: on macOS the tray is an NSStatusItem, and its
// NSApplication run loop is the process's one UI loop, which AppKit only
// runs on the main thread. RunTray takes the main thread there; windows
// are driven from another goroutine, and glaze builds them on the main
// thread through that same loop.
const TrayNeedsMainThread = true

// RunTray shows the menu-bar item (crgimenes/native/tray: NSStatusItem
// over purego, no cgo) and runs the application's run loop until ctx is
// done. It must be called from the main goroutine, locked to the main OS
// thread. cfg.OnReady runs once the loop is turning; until then nothing
// else may touch AppKit.
//
// The run loop also serves every BOSSMCP window, so cancel ctx only after
// the last one has closed: glaze tears a window down on the main thread
// through this loop.
func RunTray(ctx context.Context, cfg TrayConfig) error {
	icon, err := menuBarIcon(cfg.Icons)
	if err != nil {
		return err
	}
	items := func() []tray.Item {
		out := make([]tray.Item, 0, len(cfg.Menu))
		for _, it := range cfg.Menu {
			label := it.Label
			if it.LabelFunc != nil {
				label = it.LabelFunc()
			}
			// native/tray has no NSMenuItem state; a leading check mark
			// is how the checkbox reads in the menu.
			if it.Checked != nil && it.Checked() {
				label = "✓ " + label
			}
			// native/tray calls OnClick on the main thread, which must
			// stay free to run the windows a click opens.
			click := it.OnClick
			out = append(out, tray.Item{Title: label, OnClick: func() {
				if click != nil {
					go click()
				}
			}})
		}
		return out
	}
	return tray.Run(tray.Config{
		Tooltip: cfg.Title,
		Icon:    icon,
		Items:   items(),
		OnReady: func() {
			installEditMenu()
			// tray.Stop is a no-op until the loop runs, so ctx is watched
			// only from here on: a ctx already done stops it at once.
			go func() {
				for {
					select {
					case <-ctx.Done():
						tray.Stop()
						return
					case <-cfg.Refresh:
						tray.SetItems(items())
					}
				}
			}()
			if cfg.OnReady != nil {
				cfg.OnReady()
			}
		},
	})
}

// menuBarIcon is the largest of icons as PNG; AppKit scales it into the
// menu bar, sharp on Retina displays too.
func menuBarIcon(icons []image.Image) ([]byte, error) {
	var best image.Image
	for _, img := range icons {
		if best == nil || img.Bounds().Dx() > best.Bounds().Dx() {
			best = img
		}
	}
	if best == nil {
		return nil, nil
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, best); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// installEditMenu gives the app a main menu with the standard Edit items.
// A menu-bar app never shows its main menu, but AppKit still routes key
// equivalents through it: without these, Cmd+V can't paste an API key
// into the accounts window. Runs on the main thread (OnReady).
func installEditMenu() {
	menu.Set([]menu.Item{
		{Title: "BOSSMCP"},
		{Title: "Edit", Submenu: []menu.Item{
			{Title: "Undo", Shortcut: "cmd+z", Selector: "undo:"},
			{Title: "Redo", Shortcut: "cmd+shift+z", Selector: "redo:"},
			{Separator: true},
			{Title: "Cut", Shortcut: "cmd+x", Selector: "cut:"},
			{Title: "Copy", Shortcut: "cmd+c", Selector: "copy:"},
			{Title: "Paste", Shortcut: "cmd+v", Selector: "paste:"},
			{Title: "Select All", Shortcut: "cmd+a", Selector: "selectAll:"},
		}},
	}, menu.Options{})
}
