package ui

import (
	"strings"
	"testing"
	"time"
)

func TestHistoryFilterDates(t *testing.T) {
	af, err := historyFilter{From: "2026-10-01", To: "2026-10-03", Venue: "deribit", Decision: "approved"}.toAudit()
	if err != nil {
		t.Fatal(err)
	}
	if !af.From.Equal(time.Date(2026, 10, 1, 0, 0, 0, 0, time.Local)) || !af.To.Equal(time.Date(2026, 10, 4, 0, 0, 0, 0, time.Local)) {
		t.Fatalf("range = %v .. %v; the To day must be included whole", af.From, af.To)
	}
	if _, err := (historyFilter{From: "yesterday"}).toAudit(); err == nil {
		t.Fatal("bad date accepted")
	}
}

// Every page renders in every language through html/template, with the
// catalog attached for its script.
func TestPagesRender(t *testing.T) {
	for _, lang := range []string{"en", "es", "pt"} {
		u := New(lang)
		for _, name := range []string{"accounts.html", "consent.html", "history.html"} {
			html, err := u.page(name, map[string]any{"Title": "t <b>x</b>", "Body": "b"})
			if err != nil {
				t.Fatalf("%s %s: %v", lang, name, err)
			}
			if !strings.Contains(html, `lang="`+lang+`"`) {
				t.Errorf("%s %s: no lang attribute", lang, name)
			}
			if strings.Contains(html, "<b>x</b>") {
				t.Errorf("%s %s: title not escaped", lang, name)
			}
		}
	}
}
