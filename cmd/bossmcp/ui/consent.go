package ui

import (
	"bytes"
	"context"
	_ "embed"
	"html/template"
	"sync"

	"github.com/crgimenes/glaze"
)

//go:embed consent.html
var consentHTML string

var consentTmpl = template.Must(template.New("consent").Parse(consentHTML))

// AskConsent is mcp.WindowPrompt: a window with the prompt and
// Rejeitar/Aprovar buttons. Closing the window, or ctx ending, is a no.
func (u *UI) AskConsent(ctx context.Context, title, body string) (bool, error) {
	var buf bytes.Buffer
	// html/template escapes title/body: they carry account names the AI
	// chose, which must render as text, never as markup.
	if err := consentTmpl.Execute(&buf, struct{ Title, Body string }{title, body}); err != nil {
		return false, err
	}
	var (
		mu       sync.Mutex
		approved bool
	)
	err := u.show(ctx, "", title, 480, 280, func(w glaze.WebView) error {
		if err := w.Bind("bossDecide", func(ok bool) error {
			mu.Lock()
			approved = ok
			mu.Unlock()
			w.Terminate()
			return nil
		}); err != nil {
			return err
		}
		w.SetHtml(buf.String())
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
