package sys

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// ErrTemporaryBinary means the running executable lives in a temporary
// directory (`go run`, a test binary): an autostart entry pointing at it
// would break as soon as that file is cleaned up, so none is written.
var ErrTemporaryBinary = errors.New("sys: refusing to autostart a binary in a temporary directory")

// isTemporary reports whether exe is inside os.TempDir, comparing both as
// given and with symlinks resolved: on macOS $TMPDIR is /var/folders/...
// while os.Executable reports /private/var/folders/....
func isTemporary(exe string) bool {
	tmps, exes := resolved(os.TempDir()), resolved(exe)
	for _, t := range tmps {
		for _, e := range exes {
			if strings.HasPrefix(e, filepath.Clean(t)+string(os.PathSeparator)) {
				return true
			}
		}
	}
	return false
}

func resolved(p string) []string {
	if r, err := filepath.EvalSymlinks(p); err == nil && r != p {
		return []string{p, r}
	}
	return []string{p}
}
