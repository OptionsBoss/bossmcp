// Package ui is BOSSMCP's windows: the accounts wizard and the consent
// fallback, each a glaze WebView (the system WebKitGTK/WKWebView/WebView2,
// pure Go via purego). Pages talk to Go only through glaze's JS bridge
// (Bind) -- there is no HTTP server behind them, so BOSSMCP opens no port
// for its UI and no other local process or web page can drive it
// (PROMPT.md §0, §13).
package ui

import (
	"context"
	"sync"

	"github.com/crgimenes/glaze"
)

// UI runs one window at a time on the UI thread. One at a time keeps the
// loop simple and is what the app needs: the wizard is opened from the
// tray, and a consent prompt that has to wait for the wizard to close
// just times out into a "no", which is the safe direction.
type UI struct {
	reqs chan *request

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

func New() *UI { return &UI{reqs: make(chan *request)} }

// Loop runs windows until ctx is done. It must be called from the main
// goroutine, locked to the main OS thread (cmd/bossmcp's init does that):
// GTK, and AppKit later, only work from the thread they were initialized
// on.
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
