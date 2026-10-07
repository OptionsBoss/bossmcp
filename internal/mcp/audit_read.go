package mcp

import (
	"bufio"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"time"
)

// AuditFilter narrows ReadAudit; zero fields don't filter.
type AuditFilter struct {
	From, To time.Time // To is exclusive
	Venue    string
	Decision Decision
}

// ReadAudit returns audit.log's entries matching f, newest first, at most
// limit of them (truncated reports whether more matched). It's the
// history window's source -- the human's view of what the AI did; nothing
// on the MCP side ever calls it (PROMPT.md Q4).
func ReadAudit(path string, f AuditFilter, limit int) (entries []AuditEntry, truncated bool, err error) {
	fh, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	defer fh.Close()
	sc := bufio.NewScanner(fh)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	for sc.Scan() {
		var e AuditEntry
		// A line that doesn't parse (a crash mid-write before O_APPEND's
		// single write, a hand edit) is skipped rather than hiding the
		// rest of the history.
		if json.Unmarshal(sc.Bytes(), &e) != nil || !f.match(e) {
			continue
		}
		entries = append(entries, e)
	}
	if err := sc.Err(); err != nil {
		return nil, false, err
	}
	slices.Reverse(entries)
	if limit > 0 && len(entries) > limit {
		return entries[:limit], true, nil
	}
	return entries, false, nil
}

func (f AuditFilter) match(e AuditEntry) bool {
	if !f.From.IsZero() && e.TS.Before(f.From) {
		return false
	}
	if !f.To.IsZero() && !e.TS.Before(f.To) {
		return false
	}
	if f.Decision != "" && e.Decision != f.Decision {
		return false
	}
	if f.Venue != "" {
		var p struct {
			Venue string `json:"venue"`
		}
		json.Unmarshal(e.Params, &p)
		if p.Venue != f.Venue {
			return false
		}
	}
	return true
}
