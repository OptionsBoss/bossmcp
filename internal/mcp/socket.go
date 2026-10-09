package mcp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
)

// The daemon and `bossmcp bridge` meet on a Unix socket inside a 0700
// per-user directory, and Serve also checks every connection's peer user
// id with the kernel (peerUID): only the user's own processes get a
// session. That replaces PROMPT.md §7's pairing file -- a key readable by
// exactly the same processes that can already reach the socket adds
// nothing (PROMPT.md §0, phase 5). Nothing ever listens on TCP, so BOSSMCP
// opens no network port at all (PROMPT.md §13).

// ErrAlreadyRunning means another daemon is already serving on the socket.
var ErrAlreadyRunning = errors.New("bossmcp is already running")

// SocketPath is $XDG_RUNTIME_DIR/bossmcp/mcp.sock -- the runtime dir is
// per-user, 0700 and cleared at logout, which is exactly a socket's
// lifetime -- falling back to the user config dir where there's none
// (always on macOS: ~/Library/Application Support/bossmcp/mcp.sock, next
// to the config, in the same 0700 directory).
func SocketPath() (string, error) {
	dir := os.Getenv("XDG_RUNTIME_DIR")
	if dir == "" {
		d, err := os.UserConfigDir()
		if err != nil {
			return "", err
		}
		dir = d
	}
	return filepath.Join(dir, "bossmcp", "mcp.sock"), nil
}

// Listen claims the socket at path. A socket file nobody answers on is a
// crashed daemon's leftover and is replaced; one somebody answers on is
// ErrAlreadyRunning, never stolen.
func Listen(path string) (net.Listener, error) {
	if max := maxSocketPath(); len(path) > max {
		return nil, fmt.Errorf("socket path %s is %d bytes, longer than the %d this OS allows; choose a shorter one with -socket", path, len(path), max)
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	// MkdirAll leaves an existing directory's mode alone; tighten it in
	// case something else created it looser.
	if err := os.Chmod(dir, 0o700); err != nil {
		return nil, err
	}
	if c, err := net.Dial("unix", path); err == nil {
		c.Close()
		return nil, ErrAlreadyRunning
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	return net.Listen("unix", path)
}

// maxSocketPath is the longest path a Unix socket can bind to: sun_path
// holds 104 bytes on macOS and the BSDs, 108 on Linux, NUL included. A
// longer one fails deep in bind(2) with a bare "invalid argument".
func maxSocketPath() int {
	if runtime.GOOS == "linux" {
		return 107
	}
	return 103
}

// Bridge relays an AI client's stdio to the daemon's socket, for clients
// (Claude Desktop, Claude Code) that launch MCP servers as a subprocess.
// It returns when either side hangs up.
func Bridge(ctx context.Context, path string, in io.Reader, out io.Writer) error {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", path)
	if err != nil {
		return fmt.Errorf("cannot reach the BOSSMCP daemon at %s (is it running?): %w", path, err)
	}
	defer conn.Close()

	go func() {
		io.Copy(conn, in)
		// Client closed stdin: let the daemon see EOF and end the
		// session, while still flushing whatever it sends back.
		if uc, ok := conn.(*net.UnixConn); ok {
			uc.CloseWrite()
		}
	}()
	go func() {
		<-ctx.Done()
		conn.Close()
	}()
	_, err = io.Copy(out, conn)
	if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
		return nil
	}
	return err
}
