package mcp

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/trumae/goboss/bossmcp/internal/notify"
	"github.com/trumae/goboss/bossmcp/internal/text"
)

// DefaultConsentTimeout is PROMPT.md D8's 30s.
const DefaultConsentTimeout = 30 * time.Second

const (
	CodeConsentDenied      ErrorCode = "consent_denied"
	CodeConsentTimeout     ErrorCode = "consent_timeout"
	CodeConsentUnavailable ErrorCode = "consent_unavailable"
)

// Decision is what the human answered, as recorded in the audit log.
type Decision string

const (
	DecisionNA          Decision = "n/a" // the tool needs no consent
	DecisionApproved    Decision = "approved"
	DecisionDenied      Decision = "denied"
	DecisionTimeout     Decision = "timeout"
	DecisionUnavailable Decision = "unavailable"
)

// WindowPrompt asks for consent in a BOSSMCP window instead of a
// notification. It returns when the human clicks a button (true =
// approve), closes the window (false), or ctx is done (which must close
// the window). It's the fallback for notification servers without action
// buttons -- in place of PROMPT.md D12's browser deep link, which would
// have needed a local HTTP endpoint that mutates state (PROMPT.md §0).
type WindowPrompt func(ctx context.Context, title, body string) (approved bool, err error)

// Consent is the gate every state-changing tool passes through (PROMPT.md
// §5.3): nothing changes unless a human explicitly approves, and anything
// short of that -- a rejection, a dismissed notification, silence until
// the timeout, no way to ask at all -- is a no.
type Consent struct {
	Notifier notify.Notifier // nil when there's no notification server
	Window   WindowPrompt    // nil when there's no display
	Timeout  time.Duration
	// Lang is the language prompts and buttons are shown in -- BOSSMCP's
	// UI language, not the AI's.
	Lang string

	// turn admits one prompt at a time (PROMPT.md §0, phase 5: D2's one
	// approval per action, never an "approve all"). Several requests at
	// once queue instead of stacking notifications a person could click
	// through without reading.
	turnOnce sync.Once
	turn     chan struct{}
}

// Prompt is one consent question.
type Prompt struct {
	Title string
	Body  string
	// Details, when set, adds a "Detalhes" button (PROMPT.md Q3: orders
	// get one, a cancel doesn't): it opens the consent window with this
	// longer text -- the full preview -- where the answer is then given.
	Details string
}

// Ask shows p and waits for an answer. It returns the decision and an id
// that ties the audit entry to this prompt.
func (c *Consent) Ask(ctx context.Context, p Prompt) (Decision, string) {
	id := newConsentID()
	c.turnOnce.Do(func() { c.turn = make(chan struct{}, 1) })
	select {
	case c.turn <- struct{}{}:
		defer func() { <-c.turn }()
	case <-ctx.Done():
		// The caller gave up while queued behind another prompt.
		return DecisionTimeout, id
	}
	// The timeout starts once the prompt is on screen, not while queued.
	timeout := c.Timeout
	if timeout <= 0 {
		timeout = DefaultConsentTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	windowText := p.Body
	if p.Details != "" {
		windowText = p.Details
	}
	if c.Notifier != nil && c.Notifier.SupportsActions() {
		actions := []notify.Action{
			{Key: "approve", Label: text.T(c.Lang, "consent.approve")},
			{Key: "deny", Label: text.T(c.Lang, "consent.deny")},
		}
		if p.Details != "" {
			// "default" is what most servers invoke on a click on the
			// notification's body; it means "show me more" too.
			details := text.T(c.Lang, "consent.details")
			actions = append(actions, notify.Action{Key: "details", Label: details}, notify.Action{Key: "default", Label: details})
		}
		r, err := c.Notifier.Notify(ctx, notify.Request{Title: p.Title, Body: p.Body, Critical: true, Actions: actions})
		if err == nil {
			details := r.Outcome == notify.ActionInvoked && (r.Action == "details" || r.Action == "default")
			switch {
			case r.Outcome == notify.ActionInvoked && r.Action == "approve":
				return DecisionApproved, id
			case details && p.Details != "" && c.Window != nil:
				// Same deadline: opening the details doesn't buy time.
				return c.askWindow(ctx, id, p.Title, windowText)
			case errors.Is(ctx.Err(), context.DeadlineExceeded):
				return DecisionTimeout, id
			default:
				// "deny", a dismissed notification, the server expiring it:
				// all of them are not a yes.
				return DecisionDenied, id
			}
		}
		slog.Warn("consent notification failed; trying the consent window", "consent_id", id, "err", err)
	}
	if c.Window != nil {
		return c.askWindow(ctx, id, p.Title, windowText)
	}
	return DecisionUnavailable, id
}

func (c *Consent) askWindow(ctx context.Context, id, title, text string) (Decision, string) {
	ok, err := c.Window(ctx, title, text)
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return DecisionTimeout, id
	case err != nil:
		slog.Warn("consent window failed", "consent_id", id, "err", err)
		return DecisionUnavailable, id
	case ok:
		return DecisionApproved, id
	default:
		return DecisionDenied, id
	}
}

// decisionError is the tool error for every decision that isn't approval.
func decisionError(d Decision) *Error {
	switch d {
	case DecisionDenied:
		return &Error{Code: CodeConsentDenied, Message: "the user rejected this action"}
	case DecisionTimeout:
		return &Error{Code: CodeConsentTimeout, Message: "the user did not answer in time; nothing was changed"}
	default:
		return &Error{Code: CodeConsentUnavailable, Message: "BOSSMCP has no way to ask the user for consent right now (no notification server and no display); nothing was changed"}
	}
}

func newConsentID() string {
	b := make([]byte, 8)
	rand.Read(b)
	return hex.EncodeToString(b)
}
