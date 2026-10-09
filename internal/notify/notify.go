// Package notify shows native desktop notifications with action buttons
// and waits for the user's answer -- the delivery half of BOSSMCP's
// consent gate (PROMPT.md D12). Linux talks to org.freedesktop.Notifications
// over D-Bus. Elsewhere New returns ErrUnsupported and consent is asked in
// a BOSSMCP window instead: on macOS, UNUserNotificationCenter only works
// for a signed .app bundle the user has authorized, and only shows buttons
// that stay on screen if they chose the "Alerts" style for it.
package notify

import (
	"context"
	"errors"
	"time"
)

// ErrUnsupported means there is no notification backend on this platform.
var ErrUnsupported = errors.New("notify: desktop notifications not supported on this platform")

// Action is one button on a notification.
type Action struct {
	Key   string
	Label string
}

// Request is one notification.
type Request struct {
	Title   string
	Body    string
	Actions []Action
	// Critical asks the notification server to keep the notification on
	// screen until answered (GNOME and most others honor it), which is
	// what a consent prompt wants: a toast that slides away after a few
	// seconds is a consent nobody saw.
	Critical bool
}

// Outcome is how a notification ended.
type Outcome int

const (
	// ActionInvoked: the user clicked one of the Request's Actions.
	ActionInvoked Outcome = iota
	// Dismissed: the user closed it without choosing.
	Dismissed
	// Expired: the server, or the caller's context, took it down first.
	Expired
)

// Result is a notification's outcome; Action is set for ActionInvoked.
type Result struct {
	Outcome Outcome
	Action  string
}

// Notifier shows notifications.
type Notifier interface {
	// Notify shows req and blocks until the user answers or ctx is done;
	// in the latter case the notification is withdrawn from the screen
	// and the result is Expired, so a button can never be clicked after
	// the caller stopped listening for it.
	Notify(ctx context.Context, req Request) (Result, error)
	// SupportsActions reports whether the server shows buttons at all.
	// Without them a consent prompt has to happen somewhere else.
	SupportsActions() bool
	Close() error
}

// closeTimeout bounds the D-Bus call that withdraws an expired
// notification; a hung notification server must not hang the caller.
const closeTimeout = 2 * time.Second
