package ui

import (
	"context"
	"time"

	"github.com/crgimenes/glaze"

	"github.com/trumae/goboss/bossmcp/internal/mcp"
	"github.com/trumae/goboss/bossmcp/internal/text"
)

// historyLimit keeps the window responsive on a long-lived audit.log;
// the filters narrow it down.
const historyLimit = 500

type historyFilter struct {
	From     string `json:"from"` // YYYY-MM-DD, local time, inclusive
	To       string `json:"to"`   // YYYY-MM-DD, local time, inclusive
	Venue    string `json:"venue"`
	Decision string `json:"decision"`
}

type historyView struct {
	Entries   []mcp.AuditEntry `json:"entries"`
	Truncated bool             `json:"truncated"`
	Limit     int              `json:"limit"`
}

// OpenHistory shows audit.log -- what the AI asked for and what the
// person answered (PROMPT.md phase 5). It's the only reader of the log;
// the AI has no way to see it (Q4).
func (u *UI) OpenHistory(ctx context.Context, auditPath string) error {
	return u.show(ctx, "history", text.T(u.lang, "hist.title"), 980, 640, u.historyBuild(auditPath))
}

func (u *UI) historyBuild(auditPath string) func(glaze.WebView) error {
	return func(w glaze.WebView) error {
		if err := w.Bind("bossHistory", func(f historyFilter) (historyView, error) {
			af, err := f.toAudit()
			if err != nil {
				return historyView{}, err
			}
			entries, truncated, err := mcp.ReadAudit(auditPath, af, historyLimit)
			if err != nil {
				return historyView{}, err
			}
			if entries == nil {
				entries = []mcp.AuditEntry{}
			}
			return historyView{Entries: entries, Truncated: truncated, Limit: historyLimit}, nil
		}); err != nil {
			return err
		}
		html, err := u.page("history.html", map[string]any{})
		if err != nil {
			return err
		}
		w.SetHtml(html)
		return nil
	}
}

func (f historyFilter) toAudit() (mcp.AuditFilter, error) {
	af := mcp.AuditFilter{Venue: f.Venue, Decision: mcp.Decision(f.Decision)}
	if f.From != "" {
		t, err := time.ParseInLocation("2006-01-02", f.From, time.Local)
		if err != nil {
			return af, err
		}
		af.From = t
	}
	if f.To != "" {
		t, err := time.ParseInLocation("2006-01-02", f.To, time.Local)
		if err != nil {
			return af, err
		}
		af.To = t.AddDate(0, 0, 1) // the whole "to" day
	}
	return af, nil
}
