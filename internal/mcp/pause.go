package mcp

import (
	"sync"
	"time"
)

// CodePaused is every tool's answer while the user has paused the AI.
const CodePaused ErrorCode = "paused"

// DefaultPause is how long "Pausar IA" lasts before access resumes on its
// own (PROMPT.md D7: a toggle with a timeout), unless prefs say otherwise.
const DefaultPause = time.Hour

// Pause is the tray's "Pausar IA" switch (D7). While it's on, every tool
// and resource fails immediately with "paused" -- read-only ones too, and
// nothing is queued for later (Q5): the point of pausing is that the AI
// gets nothing at all until the human says so.
type Pause struct {
	mu       sync.Mutex
	until    time.Time
	timer    *time.Timer
	now      func() time.Time
	onChange func()
}

// NewPause makes a Pause. onChange runs whenever it switches on or off --
// including when a timed pause runs out on its own -- so the tray can
// redraw its checkbox.
func NewPause(onChange func()) *Pause {
	return &Pause{now: time.Now, onChange: onChange}
}

// For pauses the AI for d from now.
func (p *Pause) For(d time.Duration) {
	p.mu.Lock()
	p.until = p.now().Add(d)
	if p.timer != nil {
		p.timer.Stop()
	}
	p.timer = time.AfterFunc(d, p.changed)
	p.mu.Unlock()
	p.changed()
}

// Resume ends a pause early.
func (p *Pause) Resume() {
	p.mu.Lock()
	p.until = time.Time{}
	if p.timer != nil {
		p.timer.Stop()
		p.timer = nil
	}
	p.mu.Unlock()
	p.changed()
}

// Until reports whether the AI is paused, and until when.
func (p *Pause) Until() (time.Time, bool) {
	if p == nil {
		return time.Time{}, false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.until, p.now().Before(p.until)
}

func (p *Pause) changed() {
	if p.onChange != nil {
		p.onChange()
	}
}

func pausedError(until time.Time) *Error {
	return &Error{Code: CodePaused, Message: "the user has paused BOSSMCP's AI access until " +
		until.Format(time.RFC3339) + "; nothing was done. Don't retry before then unless the user says they resumed it."}
}
