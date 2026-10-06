// Command bossmcp is the BOSSMCP desktop daemon: a system-tray process
// that will act as an MCP gatekeeper between an AI client and the option
// venues BOSS already reads (see PROMPT.md). Phase 1 is only the
// skeleton -- the tray icon and a "Sair" menu item that exits cleanly;
// the MCP server, credentials and consent gate come in later phases.
//
// It lives in its own Go module (bossmcp/go.mod) so nothing it ever links
// in -- D-Bus now, a keyring and authenticated venue clients later --
// reaches cmd/boss's build graph.
package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/trumae/goboss/bossmcp/internal/sys"
)

func main() {
	logLevel := flag.String("log-level", "info", "log level: debug, info, warn or error")
	flag.Parse()

	var level slog.Level
	if err := level.UnmarshalText([]byte(*logLevel)); err != nil {
		slog.Error("invalid -log-level", "value", *logLevel, "err", err)
		os.Exit(2)
	}
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level})))

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := run(ctx, stop); err != nil {
		slog.Error("bossmcp exiting", "err", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, quit context.CancelFunc) error {
	icons, err := trayIcons()
	if err != nil {
		return err
	}
	err = sys.RunTray(ctx, sys.TrayConfig{
		ID:    "bossmcp",
		Title: "BOSSMCP",
		Icons: icons,
		Menu:  []sys.MenuItem{{Label: "Sair", OnClick: quit}},
	})
	if errors.Is(err, sys.ErrUnsupported) {
		// The daemon's real job (MCP, from phase 2 on) doesn't need a
		// tray, so a platform without one keeps running until signalled.
		slog.Warn("no system tray on this platform; running without one")
		<-ctx.Done()
		return nil
	}
	return err
}
