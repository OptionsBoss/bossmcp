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
//	bossmcp pass set|show|clear
//	                 the BOSS pass (also in the tray: BOSS pass…)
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

	api "github.com/OptionsBoss/boss-api"

	"github.com/OptionsBoss/bossmcp/cmd/bossmcp/ui"
	"github.com/OptionsBoss/bossmcp/internal/mcp"
	"github.com/OptionsBoss/bossmcp/internal/notify"
	"github.com/OptionsBoss/bossmcp/internal/secrets"
	"github.com/OptionsBoss/bossmcp/internal/site"
	"github.com/OptionsBoss/bossmcp/internal/sys"
	"github.com/OptionsBoss/bossmcp/internal/text"
	"github.com/OptionsBoss/bossmcp/internal/venue"
)

// version is the release tag, set at build time by the release workflow
// (-ldflags "-X main.version=..."); a local build reports the dev value.
var version = "0.1.0-dev"

// The main goroutine runs the UI -- the windows loop (ui.UI.Loop) on
// Linux, the tray's AppKit run loop on macOS -- and the toolkits only work
// from the OS thread they were initialized on; on macOS that must be the
// process's first thread. Locking here, before main runs, keeps the main
// goroutine on it.
func init() { runtime.LockOSThread() }

func main() {
	args := os.Args[1:]
	if len(args) > 0 && args[0] == "pass" {
		if err := runPassCmd(args[1:]); err != nil {
			fmt.Fprintln(os.Stderr, "bossmcp pass:", err)
			os.Exit(1)
		}
		return
	}
	cmd := "daemon"
	if len(args) > 0 && args[0] == "bridge" {
		cmd, args = "bridge", args[1:]
	}

	fs := flag.NewFlagSet("bossmcp "+cmd, flag.ExitOnError)
	logLevel := fs.String("log-level", "info", "log level: debug, info, warn or error")
	socket := fs.String("socket", "", "daemon socket path (default $XDG_RUNTIME_DIR/bossmcp/mcp.sock, or mcp.sock in the config dir)")
	var o daemonOpts
	if cmd == "daemon" {
		fs.StringVar(&o.lang, "lang", "en", "UI language and default content language: en, es or pt (overrides prefs.json)")
		fs.DurationVar(&o.consentTimeout, "consent-timeout", mcp.DefaultConsentTimeout, "how long a consent prompt waits for an answer before it counts as a no (overrides prefs.json)")
		fs.StringVar(&o.siteURL, "site-url", site.DefaultURL, "the BOSS site whose API (/api/v2 with your pass; /api/v1 on older sites) serves every piece of content and the quotes behind order previews")
		fs.BoolVar(&o.allowMainnet, "allow-mainnet-orders", false, "let order tools act on mainnet accounts (off: orders only go to testnet accounts; reads work on both)")
	}
	fs.Parse(args)
	o.explicit = map[string]bool{}
	fs.Visit(func(f *flag.Flag) { o.explicit[f.Name] = true })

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
	// explicit are the flags given on the command line; those win over
	// prefs.json, which wins over the defaults.
	explicit map[string]bool
}

// applyPrefs fills in what prefs.json sets, unless a flag said otherwise.
func (o *daemonOpts) applyPrefs(p secrets.Prefs) {
	if !o.explicit["lang"] && slices.Contains(api.Langs, p.Lang) {
		o.lang = p.Lang
	}
	if !o.explicit["consent-timeout"] && p.ConsentTimeoutSeconds > 0 {
		o.consentTimeout = time.Duration(p.ConsentTimeoutSeconds) * time.Second
	}
}

func runDaemon(ctx context.Context, quit context.CancelFunc, socket string, o daemonOpts) error {
	icons, err := trayIcons()
	if err != nil {
		return err
	}
	dir, err := secrets.ConfigDir()
	if err != nil {
		return err
	}
	firstRun := !secrets.PrefsExist(dir)
	prefs, err := secrets.LoadPrefs(dir)
	if err != nil {
		return err
	}
	o.applyPrefs(prefs)
	lang := o.lang
	pauseFor := mcp.DefaultPause
	if prefs.PauseMinutes > 0 {
		pauseFor = time.Duration(prefs.PauseMinutes) * time.Minute
	}

	accounts, err := secrets.Open(dir)
	if err != nil {
		return err
	}
	auditPath := filepath.Join(dir, "audit.log")
	audit, err := mcp.OpenAudit(auditPath)
	if err != nil {
		return err
	}
	defer audit.Close()

	// The tray redraws when anything it shows changes: a pause starting
	// or running out, autostart toggled.
	refresh := make(chan struct{}, 1)
	redraw := func() {
		select {
		case refresh <- struct{}{}:
		default:
		}
	}
	pause := mcp.NewPause(redraw)
	auto := newAutostart(dir, &prefs, redraw)

	windows := ui.New(lang)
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
	consent := &mcp.Consent{Notifier: notifier, Window: windows.AskConsent, Timeout: o.consentTimeout, Lang: lang}
	if o.allowMainnet {
		slog.Warn("orders on MAINNET accounts are enabled (-allow-mainnet-orders)")
	}
	boss := site.New(o.siteURL)
	passes := newPassManager(boss) // every site call now carries the pass
	trading := &mcp.Trading{
		Quotes:             boss,
		AllowMainnetOrders: o.allowMainnet,
		NewClient:          venue.NewClient,
		Membership:         &mcp.Membership{Site: boss},
	}

	ln, err := mcp.Listen(socket)
	if err != nil {
		return err
	}
	// Remove the socket on the way out, so the next start (or a bridge)
	// never mistakes a dead file for a live daemon.
	defer os.Remove(socket)
	slog.Info("serving MCP", "socket", socket, "lang", lang, "site", o.siteURL, "config", dir)

	srv := mcp.NewServer(mcp.Config{
		Version: version, Lang: lang, Site: boss, Accounts: accounts, Consent: consent,
		Trading: trading, Audit: audit, Pause: pause,
	})
	go mcp.PublishSiteResources(ctx, srv, boss, lang, pause, time.Minute)
	served := make(chan error, 1)
	go func() { served <- mcp.Serve(ctx, srv, ln) }()

	open := func(name string, f func() error) func() {
		return func() {
			if err := f(); err != nil {
				slog.Error("opening window", "window", name, "err", err)
			}
		}
	}
	trayCfg := sys.TrayConfig{
		ID:    "bossmcp",
		Title: "BOSSMCP",
		Icons: icons,
		Menu: []sys.MenuItem{
			{Label: text.T(lang, "tray.accounts"), OnClick: open("accounts", func() error { return windows.OpenAccounts(ctx, accounts) })},
			{Label: text.T(lang, "tray.history"), OnClick: open("history", func() error { return windows.OpenHistory(ctx, auditPath) })},
			{Label: text.T(lang, "tray.pass"), OnClick: open("pass", func() error { return windows.OpenPass(ctx, passes) })},
			{
				LabelFunc: func() string {
					if until, paused := pause.Until(); paused {
						return text.F(lang, "tray.pausedUntil", until.Format("15:04"))
					}
					return text.T(lang, "tray.pause")
				},
				Checked: func() bool { _, paused := pause.Until(); return paused },
				OnClick: func() {
					if _, paused := pause.Until(); paused {
						pause.Resume()
						slog.Info("AI access resumed")
					} else {
						pause.For(pauseFor)
						slog.Info("AI access paused", "for", pauseFor)
					}
				},
			},
			{Label: text.T(lang, "tray.autostart"), Checked: auto.enabled, OnClick: auto.toggle},
			{Label: text.T(lang, "tray.quit"), OnClick: quit},
		},
		Refresh: refresh,
	}

	if firstRun {
		// Onboarding (PROMPT.md phase 5): the very first run opens the
		// accounts window so setting up an account is the obvious next
		// step. Only the first -- someone who only wants the content
		// tools shouldn't get it at every login.
		if err := secrets.SavePrefs(dir, prefs); err != nil {
			slog.Warn("saving prefs.json", "err", err)
		}
		go open("accounts", func() error { return windows.OpenAccounts(ctx, accounts) })()
	}
	runUI(ctx, trayCfg, windows)
	return <-served
}

// runUI runs the tray and the windows until ctx is done. Where the tray
// owns the main thread (macOS), the windows loop runs on a goroutine once
// the tray is up, and the tray outlives it: the windows still open at
// shutdown are torn down through the tray's run loop. Elsewhere the
// windows loop keeps the main thread and the tray runs beside it.
func runUI(ctx context.Context, cfg sys.TrayConfig, windows *ui.UI) {
	if !sys.TrayNeedsMainThread {
		trayDone := make(chan struct{})
		go func() {
			defer close(trayDone)
			trayFailed(sys.RunTray(ctx, cfg))
		}()
		windows.Loop(ctx)
		<-trayDone
		return
	}

	trayCtx, stopTray := context.WithCancel(context.Background())
	defer stopTray()
	ready := make(chan struct{})
	cfg.OnReady = func() { close(ready) }
	uiDone := make(chan struct{})
	go func() {
		defer close(uiDone)
		select {
		case <-ready:
			windows.Loop(ctx)
		case <-ctx.Done():
		}
		stopTray()
	}()
	if err := sys.RunTray(trayCtx, cfg); err != nil {
		// The tray never came up, so the goroutine above never started
		// the windows loop: the windows take the main thread instead.
		trayFailed(err)
		windows.Loop(ctx)
	}
	<-uiDone
}

// trayFailed logs why there is no tray. The MCP server is the daemon's
// actual job and doesn't need one (no tray backend on this OS, no session
// bus in a headless session, ...), so it keeps serving until signalled.
func trayFailed(err error) {
	if errors.Is(err, sys.ErrUnsupported) {
		slog.Warn("no system tray on this platform; running without one")
	} else if err != nil {
		slog.Warn("system tray unavailable; running without one", "err", err)
	}
}
