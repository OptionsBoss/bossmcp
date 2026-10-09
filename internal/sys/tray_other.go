//go:build !linux && !darwin

package sys

import "context"

// TrayNeedsMainThread: see tray_darwin.go.
const TrayNeedsMainThread = false

// RunTray has no backend on this platform yet; Windows lands later behind
// its own build tag.
func RunTray(ctx context.Context, cfg TrayConfig) error {
	return ErrUnsupported
}
