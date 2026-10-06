//go:build !linux

package notify

// New has no backend outside Linux in v0.1 (PROMPT.md §0).
func New() (Notifier, error) { return nil, ErrUnsupported }
