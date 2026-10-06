// Command bossmcp is the BOSSMCP desktop daemon: a system-tray process
// that acts as an MCP gatekeeper between an AI client and the option
// venues BOSS already reads (see PROMPT.md). It serves BOSS's own content
// read-only, and the user's venue accounts (credentials in the OS
// keychain) and Deribit orders behind a consent gate. Every piece of
// content and every preview quote comes from the published BOSS site's
// API (-site-url, trumae.tech by default); BOSSMCP needs no Redis.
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
	"path/filepath"
	"runtime"
	"slices"
	"syscall"
	"time"

	"github.com/trumae/goboss/internal/api"

	"github.com/trumae/goboss/bossmcp/cmd/bossmcp/ui"
	"github.com/trumae/goboss/bossmcp/internal/mcp"
	"github.com/trumae/goboss/bossmcp/internal/notify"
	"github.com/trumae/goboss/bossmcp/internal/secrets"
	"github.com/trumae/goboss/bossmcp/internal/site"
	"github.com/trumae/goboss/bossmcp/internal/sys"
	"github.com/trumae/goboss/bossmcp/internal/venue"
)

const version = "0.1.0-dev"

// The main goroutine runs the UI loop (ui.UI.Loop), and the windowing
// toolkit only works from the OS thread it was initialized on -- on macOS
// that must be the process's first thread. Locking here, before main runs,
// keeps the main goroutine on it.
func init() { runtime.LockOSThread() }

func main() {
	args := os.Args[1:]
	cmd := "daemon"
	if len(args) > 0 && args[0] == "bridge" {
		cmd, args = "bridge", args[1:]
	}

	fs := flag.NewFlagSet("bossmcp "+cmd, flag.ExitOnError)
	logLevel := fs.String("log-level", "info", "log level: debug, info, warn or error")
	socket := fs.String("socket", "", "daemon socket path (default $XDG_RUNTIME_DIR/bossmcp/mcp.sock)")
	var o daemonOpts
	if cmd == "daemon" {
		fs.StringVar(&o.lang, "lang", "en", "default content language for MCP answers: en, es or pt")
		fs.DurationVar(&o.consentTimeout, "consent-timeout", mcp.DefaultConsentTimeout, "how long a consent prompt waits for an answer before it counts as a no")
		fs.StringVar(&o.siteURL, "site-url", site.DefaultURL, "the BOSS site whose /api/v1 serves every piece of content and the quotes behind order previews")
		fs.BoolVar(&o.allowMainnet, "allow-mainnet-orders", false, "let order tools act on mainnet accounts (off: orders only go to testnet accounts; reads work on both)")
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
		if !slices.Contains(api.Langs, o.lang) {
			fmt.Fprintf(os.Stderr, "invalid -lang %q: use en, es or pt\n", o.lang)
			os.Exit(2)
		}
		err = runDaemon(ctx, stop, path, o)
	}
	if err != nil {
		slog.Error("bossmcp exiting", "mode", cmd, "err", err)
		os.Exit(1)
	}
}

type daemonOpts struct {
	lang           string
	consentTimeout time.Duration
	siteURL        string
	allowMainnet   bool
}

func runDaemon(ctx context.Context, quit context.CancelFunc, socket string, o daemonOpts) error {
	lang := o.lang
	icons, err := trayIcons()
	if err != nil {
		return err
	}
	dir, err := secrets.ConfigDir()
	if err != nil {
		return err
	}
	accounts, err := secrets.Open(dir)
	if err != nil {
		return err
	}
	audit, err := mcp.OpenAudit(filepath.Join(dir, "audit.log"))
	if err != nil {
		return err
	}
	defer audit.Close()

	windows := ui.New()
	notifier, err := notify.New()
	if err != nil {
		// Consent still works through the consent window; without a
		// display either, consent-requiring tools fail closed.
		slog.Warn("no desktop notifications; consent will use a BOSSMCP window", "err", err)
		notifier = nil
	} else {
		defer notifier.Close()
		if !notifier.SupportsActions() {
			slog.Warn("notification server shows no buttons; consent will use a BOSSMCP window")
		}
	}
	consent := &mcp.Consent{Notifier: notifier, Window: windows.AskConsent, Timeout: o.consentTimeout}
	if o.allowMainnet {
		slog.Warn("orders on MAINNET accounts are enabled (-allow-mainnet-orders)")
	}
	boss := site.New(o.siteURL)
	trading := &mcp.Trading{
		Quotes:             boss,
		AllowMainnetOrders: o.allowMainnet,
		NewClient:          venue.NewClient,
	}

	ln, err := mcp.Listen(socket)
	if err != nil {
		return err
	}
	// Remove the socket on the way out, so the next start (or a bridge)
	// never mistakes a dead file for a live daemon.
	defer os.Remove(socket)
	slog.Info("serving MCP", "socket", socket, "lang", lang, "site", o.siteURL, "config", dir)

	served := make(chan error, 1)
	go func() {
		served <- mcp.Serve(ctx, mcp.NewServer(mcp.Config{
			Version: version, Lang: lang, Site: boss, Accounts: accounts, Consent: consent, Trading: trading, Audit: audit,
		}), ln)
	}()

	trayDone := make(chan struct{})
	go func() {
		defer close(trayDone)
		err := sys.RunTray(ctx, sys.TrayConfig{
			ID:    "bossmcp",
			Title: "BOSSMCP",
			Icons: icons,
			Menu: []sys.MenuItem{
				{Label: "Contas…", OnClick: func() {
					if err := windows.OpenAccounts(ctx, accounts); err != nil {
						slog.Error("opening accounts window", "err", err)
					}
				}},
				{Label: "Sair", OnClick: quit},
			},
		})
		// The MCP server is the daemon's actual job and doesn't need a
		// tray (no tray backend on this OS, no session bus in a headless
		// session, ...), so keep serving until signalled.
		if errors.Is(err, sys.ErrUnsupported) {
			slog.Warn("no system tray on this platform; running without one")
		} else if err != nil {
			slog.Warn("system tray unavailable; running without one", "err", err)
		}
	}()

	windows.Loop(ctx)
	<-trayDone
	return <-served
}
