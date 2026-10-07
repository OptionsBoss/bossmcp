package ui

import (
	"context"
	"sync"

	"github.com/crgimenes/glaze"
)

// AskConsent is mcp.WindowPrompt: a window with the prompt and
// reject/approve buttons. Closing the window, or ctx ending, is a no.
func (u *UI) AskConsent(ctx context.Context, title, body string) (bool, error) {
	// html/template escapes title/body: they carry account names the AI
	// chose, which must render as text, never as markup.
	html, err := u.page("consent.html", map[string]any{"Title": title, "Body": body})
	if err != nil {
		return false, err
	}
	var (
		mu       sync.Mutex
		approved bool
	)
	err = u.show(ctx, "", title, 520, 340, func(w glaze.WebView) error {
		if err := w.Bind("bossDecide", func(ok bool) error {
			mu.Lock()
			approved = ok
			mu.Unlock()
			w.Terminate()
			return nil
		}); err != nil {
			return err
		}
		w.SetHtml(html)
		return nil
	})
	if err != nil {
		return false, err
	}
	if ctx.Err() != nil {
		return false, nil
	}
	mu.Lock()
	defer mu.Unlock()
	return approved, nil
}
