package mcp

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log/slog"
	"time"

	"github.com/trumae/goboss/bossmcp/internal/notify"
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
}

// Ask shows title/body and waits for an answer. It returns the decision
// and an id that ties the audit entry to this prompt.
func (c *Consent) Ask(ctx context.Context, title, body string) (Decision, string) {
	id := newConsentID()
	timeout := c.Timeout
	if timeout <= 0 {
		timeout = DefaultConsentTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	if c.Notifier != nil && c.Notifier.SupportsActions() {
		r, err := c.Notifier.Notify(ctx, notify.Request{
			Title: title, Body: body, Critical: true,
			Actions: []notify.Action{{Key: "approve", Label: "Aprovar"}, {Key: "deny", Label: "Rejeitar"}},
		})
		if err == nil {
			switch {
			case r.Outcome == notify.ActionInvoked && r.Action == "approve":
				return DecisionApproved, id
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
		ok, err := c.Window(ctx, title, body)
		switch {
		case errors.Is(ctx.Err(), context.DeadlineExceeded):
			return DecisionTimeout, id
		case err != nil:
			slog.Warn("consent window failed", "consent_id", id, "err", err)
		case ok:
			return DecisionApproved, id
		default:
			return DecisionDenied, id
		}
	}
	return DecisionUnavailable, id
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
