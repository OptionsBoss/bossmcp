package mcp

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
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
	r := bufio.NewReaderSize(fh, 64<<10)
	for {
		line, tooLong, err := readLine(r, maxAuditLine)
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, false, err
		}
		var e AuditEntry
		// A line that doesn't parse (a crash mid-write before O_APPEND's
		// single write, a hand edit) is skipped rather than hiding the
		// rest of the history.
		if !tooLong && json.Unmarshal(line, &e) == nil && f.match(e) {
			entries = append(entries, e)
		}
		if err != nil {
			break
		}
	}
	slices.Reverse(entries)
	if limit > 0 && len(entries) > limit {
		return entries[:limit], true, nil
	}
	return entries, false, nil
}

// maxAuditLine is the longest line ReadAudit takes in. log never writes
// one near it (maxAuditParams); a log from before that limit may hold one,
// and it must not hide every other entry.
const maxAuditLine = 4 << 20

// readLine reads one line, dropping what goes past max (tooLong). err is
// io.EOF on the last one.
func readLine(r *bufio.Reader, max int) (line []byte, tooLong bool, err error) {
	for {
		part, err := r.ReadSlice('\n')
		if tooLong = tooLong || len(line)+len(part) > max; tooLong {
			line = nil
		} else {
			line = append(line, part...)
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			return line, tooLong, err
		}
	}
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
