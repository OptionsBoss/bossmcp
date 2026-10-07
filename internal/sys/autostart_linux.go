//go:build linux

package sys

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// Autostart on Linux is an XDG autostart entry
// ($XDG_CONFIG_HOME/autostart/bossmcp.desktop), which GNOME, KDE, XFCE
// and the rest launch at login (PROMPT.md §8, D9).

func autostartPath() (string, error) {
	d, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "autostart", "bossmcp.desktop"), nil
}

// SetAutostart writes or removes the autostart entry for exe.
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
	if strings.HasPrefix(exe, os.TempDir()+string(os.PathSeparator)) {
		return ErrTemporaryBinary
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	entry := "[Desktop Entry]\n" +
		"Type=Application\n" +
		"Name=BOSSMCP\n" +
		"Comment=MCP gatekeeper between your AI and your option venues\n" +
		"Exec=" + desktopQuote(exe) + "\n" +
		"Terminal=false\n" +
		"NoDisplay=true\n" +
		"X-GNOME-Autostart-enabled=true\n"
	return os.WriteFile(path, []byte(entry), 0o644)
}

// AutostartEnabled reports whether the entry exists.
func AutostartEnabled() bool {
	path, err := autostartPath()
	if err != nil {
		return false
	}
	_, err = os.Stat(path)
	return err == nil
}

// desktopQuote quotes an Exec argument per the Desktop Entry spec: inside
// double quotes, ", `, $ and \ are backslash-escaped (and the backslash
// itself doubled again by the file's own string escaping).
func desktopQuote(s string) string {
	r := strings.NewReplacer(`\`, `\\\\`, `"`, `\\"`, "`", "\\\\`", `$`, `\\$`)
	return `"` + r.Replace(s) + `"`
}
