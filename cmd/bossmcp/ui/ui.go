// Package ui is BOSSMCP's windows: the accounts wizard and the consent
// fallback, each a glaze WebView (the system WebKitGTK/WKWebView/WebView2,
// pure Go via purego). Pages talk to Go only through glaze's JS bridge
// (Bind) -- there is no HTTP server behind them, so BOSSMCP opens no port
// for its UI and no other local process or web page can drive it
// (PROMPT.md §0, §13).
package ui

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"html/template"
	"sync"

	"github.com/crgimenes/glaze"

	"github.com/OptionsBoss/bossmcp/internal/text"
)

//go:embed *.html
var pagesFS embed.FS

// UI runs one window at a time on the UI thread. One at a time keeps the
// loop simple and is what the app needs: the wizard is opened from the
// tray, and a consent prompt that has to wait for the wizard to close
// just times out into a "no", which is the safe direction.
type UI struct {
	lang  string
	pages *template.Template
	reqs  chan *request

	mu      sync.Mutex
	curKind string
	cur     glaze.WebView
}

type request struct {
	ctx   context.Context
	kind  string
	title string
	w, h  int
	build func(glaze.WebView) error
	done  chan error
}

// New makes the UI in lang, BOSSMCP's UI language.
func New(lang string) *UI {
	return &UI{
		lang: lang,
		pages: template.Must(template.New("").Funcs(template.FuncMap{
			"t": func(key string) string { return text.T(lang, key) },
		}).ParseFS(pagesFS, "*.html")),
		reqs: make(chan *request),
	}
}

// page renders one of the embedded pages. html/template escapes every
// value -- including the account names and prompt text an AI chose --
// and the whole catalog rides along as a data attribute for the pages'
// scripts.
func (u *UI) page(name string, data map[string]any) (string, error) {
	cat, err := json.Marshal(text.Map(u.lang))
	if err != nil {
		return "", err
	}
	data["Lang"], data["I18N"] = u.lang, string(cat)
	var buf bytes.Buffer
	if err := u.pages.ExecuteTemplate(&buf, name, data); err != nil {
		return "", err
	}
	return buf.String(), nil
}

// Loop runs windows until ctx is done. On Linux it must be called from
// the main goroutine, locked to the main OS thread (cmd/bossmcp's init
// does that): GTK only works from the thread it was initialized on. On
// macOS the main thread runs the tray's AppKit loop instead, and Loop is
// called from another goroutine once that loop is up; glaze then builds
// and drives each window on the main thread through it.
func (u *UI) Loop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case r := <-u.reqs:
			r.done <- u.run(ctx, r)
		}
	}
}

func (u *UI) run(appCtx context.Context, r *request) error {
	if err := r.ctx.Err(); err != nil {
		return err // e.g. a consent prompt that timed out while queued
	}
	// Ephemeral: nothing typed into a BOSSMCP page -- an API secret in
	// the wizard, above all -- is ever persisted by the web engine.
	w, err := glaze.NewWithOptions(glaze.Options{Ephemeral: true})
	if err != nil {
		return err
	}
	w.SetTitle(r.title)
	w.SetSize(r.w, r.h, glaze.HintNone)
	if err := r.build(w); err != nil {
		w.Destroy()
		return err
	}
	u.mu.Lock()
	u.curKind, u.cur = r.kind, w
	u.mu.Unlock()

	stopReq := context.AfterFunc(r.ctx, w.Terminate)
	stopApp := context.AfterFunc(appCtx, w.Terminate)
	w.Run()
	stopReq()
	stopApp()

	u.mu.Lock()
	u.curKind, u.cur = "", nil
	u.mu.Unlock()
	w.Destroy()
	return nil
}

// show opens a window and waits for it to close (or ctx to end, which
// closes it). If a window of the same kind is already open it is brought
// to the front instead -- a second click on "Contas…" shouldn't queue a
// second wizard behind the first. An empty kind is never deduplicated:
// two consent prompts are two separate questions.
func (u *UI) show(ctx context.Context, kind, title string, width, height int, build func(glaze.WebView) error) error {
	u.mu.Lock()
	if kind != "" && u.cur != nil && u.curKind == kind {
		w := u.cur
		u.mu.Unlock()
		w.Dispatch(w.Raise)
		return nil
	}
	u.mu.Unlock()

	r := &request{ctx: ctx, kind: kind, title: title, w: width, h: height, build: build, done: make(chan error, 1)}
	select {
	case u.reqs <- r:
	case <-ctx.Done():
		return ctx.Err()
	}
	return <-r.done
}
