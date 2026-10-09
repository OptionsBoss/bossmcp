package mcp

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// socketTempDir is a temporary directory short enough to bind a socket
// in: macOS's per-user $TMPDIR plus t.TempDir's test-named subdirectories
// easily passes sun_path's 104 bytes.
func socketTempDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "bossmcp")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

func TestListenRejectsAnOverlongPath(t *testing.T) {
	path := filepath.Join(socketTempDir(t), strings.Repeat("x", 120), "mcp.sock")
	if _, err := Listen(path); err == nil || !strings.Contains(err.Error(), "-socket") {
		t.Fatalf("Listen(%d-byte path) = %v, want a clear error", len(path), err)
	}
}

func TestListenRefusesALiveDaemonAndReplacesAStaleSocket(t *testing.T) {
	path := filepath.Join(socketTempDir(t), "run", "mcp.sock")
	ln, err := Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(filepath.Dir(path)); err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("socket dir mode = %v, %v; want 0700", fi.Mode().Perm(), err)
	}
	if _, err := Listen(path); !errors.Is(err, ErrAlreadyRunning) {
		t.Fatalf("second Listen = %v, want ErrAlreadyRunning", err)
	}

	// A crashed daemon leaves the file behind with nobody listening.
	ln.(interface{ SetUnlinkOnClose(bool) }).SetUnlinkOnClose(false)
	ln.Close()
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("stale socket file missing: %v", err)
	}
	ln2, err := Listen(path)
	if err != nil {
		t.Fatalf("Listen over a stale socket: %v", err)
	}
	ln2.Close()
}

// End to end the way an MCP client really connects: client <-> stdio
// pipes <-> Bridge <-> Unix socket <-> Serve.
func TestBridgeToDaemon(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	path := filepath.Join(socketTempDir(t), "mcp.sock")
	ln, err := Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	served := make(chan error, 1)
	go func() {
		served <- Serve(ctx, NewServer(Config{Version: "test", Lang: "en", Site: newSite(t, nil)}), ln)
	}()

	clientToBridge, bridgeIn := io.Pipe()
	bridgeOut, bridgeToClient := io.Pipe()
	bridged := make(chan error, 1)
	go func() {
		bridged <- Bridge(ctx, path, clientToBridge, bridgeToClient)
		bridgeToClient.Close()
	}()

	cs, err := sdk.NewClient(&sdk.Implementation{Name: "test"}, nil).
		Connect(ctx, &sdk.IOTransport{Reader: bridgeOut, Writer: bridgeIn}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var out listStrategiesOut
	call(t, cs, "trumae_list_strategies", nil, &out)
	if len(out.Strategies) == 0 {
		t.Fatal("no strategies through the bridge")
	}

	// Client goes away: the bridge returns, then the daemon shuts down
	// cleanly on cancel.
	cs.Close()
	select {
	case err := <-bridged:
		if err != nil {
			t.Fatalf("Bridge = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Bridge did not return after the client closed")
	}
	cancel()
	select {
	case err := <-served:
		if err != nil {
			t.Fatalf("Serve = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Serve did not return after cancel")
	}
}

func TestBridgeWithoutDaemonFailsClearly(t *testing.T) {
	err := Bridge(context.Background(), filepath.Join(socketTempDir(t), "none.sock"), nil, io.Discard)
	if err == nil {
		t.Fatal("Bridge succeeded with no daemon")
	}
}

// The kernel reports our own uid for a connection we make to ourselves --
// the check Serve applies to every bridge.
func TestPeerUIDIsTheConnectingUser(t *testing.T) {
	path := filepath.Join(socketTempDir(t), "p.sock")
	ln, err := Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		c, err := net.Dial("unix", path)
		if err == nil {
			defer c.Close()
			time.Sleep(200 * time.Millisecond)
		}
	}()
	c, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	uid, ok := peerUID(c)
	if (runtime.GOOS == "linux" || runtime.GOOS == "darwin") && (!ok || uid != uint32(os.Getuid())) {
		t.Fatalf("peerUID = %d, %v; want %d", uid, ok, os.Getuid())
	}
}
