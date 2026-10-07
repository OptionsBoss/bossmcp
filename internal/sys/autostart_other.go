//go:build !linux && !darwin

package sys

// Windows (Run registry key) comes with its platform (PROMPT.md §8).

func SetAutostart(enabled bool, exe string) error { return ErrUnsupported }

func AutostartEnabled() bool { return false }
