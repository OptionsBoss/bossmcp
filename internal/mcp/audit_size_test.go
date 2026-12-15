package mcp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// What the AI sends is what the log keeps, so one huge call must not blind
// the history window to all the others: it is logged without its input,
// and an oversized line an older version wrote is skipped.
func TestHugeCallDoesNotHideHistory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.log")
	huge, _ := json.Marshal(map[string]string{"venue": "okx", "x": strings.Repeat("a", 5<<20)})
	old, _ := json.Marshal(AuditEntry{TS: time.Now(), Action: "old_huge", Params: huge, Decision: DecisionNA})
	if err := os.WriteFile(path, append(old, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	a, err := OpenAudit(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range []AuditEntry{
		{Action: "first", Params: json.RawMessage(`{"venue":"okx"}`), Decision: DecisionApproved},
		{Action: "huge", Params: huge, Decision: DecisionDenied, Reason: strings.Repeat("é", 60000)},
		{Action: "last", Params: json.RawMessage(`{"venue":"okx"}`), Decision: DecisionApproved},
	} {
		e.TS = time.Now()
		if err := a.log(e); err != nil {
			t.Fatal(err)
		}
	}
	a.Close()
	got, _, err := ReadAudit(path, AuditFilter{Venue: "okx"}, 10)
	if err != nil || len(got) != 3 {
		t.Fatalf("%d entries, err %v; want the 3 that fit", len(got), err)
	}
	if got[0].Action != "last" || got[1].Action != "huge" || got[2].Action != "first" || len(got[1].Params) > 200 {
		t.Fatalf("entries = %+v", got)
	}
}
