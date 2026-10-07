//go:build !linux

package notify

// New has no backend outside Linux yet (see the package doc); the
// consent gate falls back to its window.
func New() (Notifier, error) { return nil, ErrUnsupported }
