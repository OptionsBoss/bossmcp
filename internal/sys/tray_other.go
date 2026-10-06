//go:build !linux

package sys

import "context"

// RunTray has no backend outside Linux in v0.1 (PROMPT.md §0); macOS and
// Windows land later behind their own build tags.
func RunTray(ctx context.Context, cfg TrayConfig) error {
	return ErrUnsupported
}
