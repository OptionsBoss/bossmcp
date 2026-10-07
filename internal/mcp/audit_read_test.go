package mcp

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestReadAuditFilters(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.log")
	lines := `{"ts":"2026-10-01T10:00:00Z","action":"venue_get_balances","params":{"venue":"deribit"},"decision":"n/a","latency_ms":1}
not json at all
{"ts":"2026-10-02T10:00:00Z","action":"venue_place_order","params":{"venue":"deribit","instrument":"X"},"decision":"approved","consent_id":"a","latency_ms":2}
{"ts":"2026-10-03T10:00:00Z","action":"venue_place_order","params":{"venue":"okx"},"decision":"denied","reason":"consent_denied","latency_ms":3}
{"ts":"2026-10-04T10:00:00Z","action":"trumae_get_strategy","params":{"slug":"long-call"},"decision":"n/a","latency_ms":4}
`
	os.WriteFile(path, []byte(lines), 0o600)
	day := func(d int) time.Time { return time.Date(2026, 10, d, 0, 0, 0, 0, time.UTC) }

	all, trunc, err := ReadAudit(path, AuditFilter{}, 0)
	if err != nil || trunc || len(all) != 4 || all[0].Action != "trumae_get_strategy" {
		t.Fatalf("all = %d entries (newest %q), %v, %v", len(all), all[0].Action, trunc, err)
	}
	for name, c := range map[string]struct {
		f    AuditFilter
		want int
	}{
		"venue":    {AuditFilter{Venue: "deribit"}, 2},
		"decision": {AuditFilter{Decision: DecisionApproved}, 1},
		"range":    {AuditFilter{From: day(2), To: day(4)}, 2},
		"combined": {AuditFilter{Venue: "deribit", From: day(2)}, 1},
	} {
		got, _, err := ReadAudit(path, c.f, 0)
		if err != nil || len(got) != c.want {
			t.Errorf("%s: %d entries, want %d (%v)", name, len(got), c.want, err)
		}
	}
	got, trunc, _ := ReadAudit(path, AuditFilter{}, 2)
	if len(got) != 2 || !trunc || got[1].Action != "venue_place_order" {
		t.Fatalf("limit: %d, %v", len(got), trunc)
	}
	if got, _, err := ReadAudit(filepath.Join(t.TempDir(), "none"), AuditFilter{}, 0); err != nil || got != nil {
		t.Fatal("missing log should be empty, not an error")
	}
}
