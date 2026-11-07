package ui

import (
	"context"

	"github.com/crgimenes/glaze"

	"github.com/OptionsBoss/bossmcp/internal/text"
)

// PassView is what the BOSS pass window shows. Error is a site code
// (pass_expired, pass_invalid, plan_required...), "offline" or "no_v2";
// the token itself never comes back to the page.
type PassView struct {
	Set        bool   `json:"set"`
	Plan       string `json:"plan"`
	Founder    bool   `json:"founder"`
	Expires    string `json:"expires"`
	QuotaLimit int    `json:"quota_limit"`
	QuotaUsed  int    `json:"quota_used"`
	ResetAt    string `json:"reset_at"`
	Error      string `json:"error"`
	Checkout   string `json:"checkout"`
}

// PassStore is the daemon's pass (cmd/bossmcp's passManager).
type PassStore interface {
	Status(ctx context.Context) PassView
	Save(ctx context.Context, token string) (PassView, error)
	Clear(ctx context.Context) (PassView, error)
}

// OpenPass shows the BOSS pass window: what the current pass is and
// today's use, paste a new one, remove it. The person at the keyboard is
// acting directly, as in the accounts wizard: no consent gate.
func (u *UI) OpenPass(ctx context.Context, store PassStore) error {
	return u.show(ctx, "pass", text.T(u.lang, "pass.title"), 560, 520, func(w glaze.WebView) error {
		binds := map[string]any{
			"bossPassStatus": func() PassView { return store.Status(ctx) },
			"bossPassSave":   func(tok string) (PassView, error) { return store.Save(ctx, tok) },
			"bossPassClear":  func() (PassView, error) { return store.Clear(ctx) },
		}
		for name, f := range binds {
			if err := w.Bind(name, f); err != nil {
				return err
			}
		}
		html, err := u.page("pass.html", map[string]any{})
		if err != nil {
			return err
		}
		w.SetHtml(html)
		return nil
	})
}
