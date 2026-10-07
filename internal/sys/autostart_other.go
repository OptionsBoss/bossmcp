//go:build !linux

package sys

// macOS (LaunchAgent) and Windows (Run registry key) come with their
// platforms (PROMPT.md §8).

func SetAutostart(enabled bool, exe string) error { return ErrUnsupported }

func AutostartEnabled() bool { return false }
