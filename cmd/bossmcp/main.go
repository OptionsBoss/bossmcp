// Command bossmcp is the BOSSMCP desktop daemon: a system-tray process
// that acts as an MCP gatekeeper between an AI client and the option
// venues BOSS already reads (see PROMPT.md). So far it serves BOSS's own
// content read-only (phase 2); credentials, venue tools and the consent
// gate come in later phases.
//
// It has two modes:
//
//	bossmcp          the daemon: tray icon + MCP server on a local socket
//	bossmcp bridge   what an MCP client launches: relays its stdio to the
//	                 daemon's socket (PROMPT.md §0)
//
// It lives in its own Go module (bossmcp/go.mod) so nothing it ever links
// in -- D-Bus now, a keyring and authenticated venue clients later --
// reaches cmd/boss's build graph.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/trumae/goboss/internal/i18n"

	"github.com/trumae/goboss/bossmcp/internal/mcp"
	"github.com/trumae/goboss/bossmcp/internal/sys"
)

const version = "0.1.0-dev"

func main() {
	args := os.Args[1:]
	cmd := "daemon"
	if len(args) > 0 && args[0] == "bridge" {
		cmd, args = "bridge", args[1:]
	}

	fs := flag.NewFlagSet("bossmcp "+cmd, flag.ExitOnError)
	logLevel := fs.String("log-level", "info", "log level: debug, info, warn or error")
	socket := fs.String("socket", "", "daemon socket path (default $XDG_RUNTIME_DIR/bossmcp/mcp.sock)")
	var langFlag *string
	if cmd == "daemon" {
		langFlag = fs.String("lang", "en", "default content language for MCP answers: en, es or pt")
	}
	fs.Parse(args)

	var level slog.Level
	if err := level.UnmarshalText([]byte(*logLevel)); err != nil {
		fmt.Fprintf(os.Stderr, "invalid -log-level %q: %v\n", *logLevel, err)
		os.Exit(2)
	}
	// stderr only: in bridge mode stdout *is* the MCP protocol stream.
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level})))

	path := *socket
	if path == "" {
		p, err := mcp.SocketPath()
		if err != nil {
			slog.Error("locating daemon socket", "err", err)
			os.Exit(1)
		}
		path = p
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var err error
	if cmd == "bridge" {
		err = mcp.Bridge(ctx, path, os.Stdin, os.Stdout)
	} else {
		lang, ok := i18n.Parse(*langFlag)
		if !ok {
			fmt.Fprintf(os.Stderr, "invalid -lang %q: use en, es or pt\n", *langFlag)
			os.Exit(2)
		}
		err = runDaemon(ctx, stop, path, lang)
	}
	if err != nil {
		slog.Error("bossmcp exiting", "mode", cmd, "err", err)
		os.Exit(1)
	}
}

func runDaemon(ctx context.Context, quit context.CancelFunc, socket string, lang i18n.Lang) error {
	icons, err := trayIcons()
	if err != nil {
		return err
	}
	ln, err := mcp.Listen(socket)
	if err != nil {
		return err
	}
	// Remove the socket on the way out, so the next start (or a bridge)
	// never mistakes a dead file for a live daemon.
	defer os.Remove(socket)
	slog.Info("serving MCP", "socket", socket, "lang", lang)

	served := make(chan error, 1)
	go func() { served <- mcp.Serve(ctx, mcp.NewServer(version, lang), ln) }()

	err = sys.RunTray(ctx, sys.TrayConfig{
		ID:    "bossmcp",
		Title: "BOSSMCP",
		Icons: icons,
		Menu:  []sys.MenuItem{{Label: "Sair", OnClick: quit}},
	})
	if err != nil {
		// The MCP server is the daemon's actual job and doesn't need a
		// tray (no tray backend on this OS, no session bus in a headless
		// session, ...), so keep serving until signalled.
		if errors.Is(err, sys.ErrUnsupported) {
			slog.Warn("no system tray on this platform; running without one")
		} else {
			slog.Warn("system tray unavailable; running without one", "err", err)
		}
		<-ctx.Done()
	}
	return <-served
}
