//go:build darwin

package sys

import (
	"bytes"
	"encoding/xml"
	"errors"
	"os"
	"path/filepath"
)

// Autostart on macOS is a per-user LaunchAgent
// (~/Library/LaunchAgents/tech.trumae.bossmcp.plist) that launchd starts
// once at login, in the GUI session (PROMPT.md §8, D9). Like the XDG entry
// on Linux it only takes effect at the next login: writing it doesn't start
// a second daemon now, and removing it doesn't stop this one.

const launchAgentLabel = "tech.trumae.bossmcp"

// home is os.UserHomeDir, a variable so tests can point it at a temporary
// directory instead of the developer's real LaunchAgents.
var home = os.UserHomeDir

func autostartPath() (string, error) {
	h, err := home()
	if err != nil {
		return "", err
	}
	return filepath.Join(h, "Library", "LaunchAgents", launchAgentLabel+".plist"), nil
}

// SetAutostart writes or removes the LaunchAgent for exe.
func SetAutostart(enabled bool, exe string) error {
	path, err := autostartPath()
	if err != nil {
		return err
	}
	if !enabled {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	if isTemporary(exe) {
		return ErrTemporaryBinary
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	// RunAtLoad without KeepAlive: started at login, and a Quit from the
	// menu bar stays quit. LimitLoadToSessionType keeps it out of ssh and
	// other non-GUI sessions, where there is no menu bar to put it in.
	plist := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>` + launchAgentLabel + `</string>
	<key>ProgramArguments</key>
	<array>
		<string>` + plistEscape(exe) + `</string>
	</array>
	<key>RunAtLoad</key>
	<true/>
	<key>LimitLoadToSessionType</key>
	<string>Aqua</string>
	<key>ProcessType</key>
	<string>Interactive</string>
</dict>
</plist>
`
	return os.WriteFile(path, []byte(plist), 0o644)
}

// AutostartEnabled reports whether the LaunchAgent exists.
func AutostartEnabled() bool {
	path, err := autostartPath()
	if err != nil {
		return false
	}
	_, err = os.Stat(path)
	return err == nil
}

func plistEscape(s string) string {
	var b bytes.Buffer
	xml.EscapeText(&b, []byte(s))
	return b.String()
}
