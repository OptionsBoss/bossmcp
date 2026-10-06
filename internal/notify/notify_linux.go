//go:build linux

package notify

import (
	"context"
	"fmt"
	"slices"
	"sync"

	"github.com/esiqveland/notify"
	"github.com/godbus/dbus/v5"
)

type linuxNotifier struct {
	conn    *dbus.Conn
	n       notify.Notifier
	actions bool

	mu      sync.Mutex
	waiting map[uint32]chan Result
}

// New connects to the session bus's notification server.
func New() (Notifier, error) {
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return nil, fmt.Errorf("notify: connecting to session bus: %w", err)
	}
	n, err := newOnConn(conn)
	if err != nil {
		conn.Close()
		return nil, err
	}
	return n, nil
}

// newOnConn takes the connection as a parameter so tests can run against a
// private bus with a fake notification server.
func newOnConn(conn *dbus.Conn) (*linuxNotifier, error) {
	ln := &linuxNotifier{conn: conn, waiting: map[uint32]chan Result{}}
	n, err := notify.New(conn,
		notify.WithOnAction(func(s *notify.ActionInvokedSignal) {
			ln.deliver(s.ID, Result{Outcome: ActionInvoked, Action: s.ActionKey})
		}),
		notify.WithOnClosed(func(s *notify.NotificationClosedSignal) {
			out := Expired
			if s.Reason == notify.ReasonDismissedByUser {
				out = Dismissed
			}
			ln.deliver(s.ID, Result{Outcome: out})
		}),
	)
	if err != nil {
		return nil, fmt.Errorf("notify: %w", err)
	}
	ln.n = n
	caps, err := n.GetCapabilities()
	if err != nil {
		n.Close()
		return nil, fmt.Errorf("notify: no notification server: %w", err)
	}
	ln.actions = slices.Contains(caps, "actions")
	return ln, nil
}

// deliver hands a signal to whoever is waiting on that notification. The
// spec sends ActionInvoked and then NotificationClosed for the same click;
// only the first one counts, the buffered channel and delete drop the rest.
func (ln *linuxNotifier) deliver(id uint32, r Result) {
	ln.mu.Lock()
	ch, ok := ln.waiting[id]
	delete(ln.waiting, id)
	ln.mu.Unlock()
	if ok {
		ch <- r
	}
}

func (ln *linuxNotifier) SupportsActions() bool { return ln.actions }

func (ln *linuxNotifier) Notify(ctx context.Context, req Request) (Result, error) {
	note := notify.Notification{AppName: "BOSSMCP", Summary: req.Title, Body: req.Body}
	for _, a := range req.Actions {
		note.Actions = append(note.Actions, notify.Action{Key: a.Key, Label: a.Label})
	}
	if req.Critical {
		note.SetUrgency(notify.UrgencyCritical)
	}

	// Register under the lock that deliver takes, so a reply can't arrive
	// between the server assigning the id and us listening for it.
	ch := make(chan Result, 1)
	ln.mu.Lock()
	id, err := ln.n.SendNotification(note)
	if err == nil {
		ln.waiting[id] = ch
	}
	ln.mu.Unlock()
	if err != nil {
		return Result{}, fmt.Errorf("notify: sending notification: %w", err)
	}

	select {
	case r := <-ch:
		return r, nil
	case <-ctx.Done():
		ln.mu.Lock()
		delete(ln.waiting, id)
		ln.mu.Unlock()
		ln.withdraw(id)
		return Result{Outcome: Expired}, nil
	}
}

func (ln *linuxNotifier) withdraw(id uint32) {
	call := ln.conn.Object("org.freedesktop.Notifications", "/org/freedesktop/Notifications").
		Go("org.freedesktop.Notifications.CloseNotification", 0, nil, id)
	ctx, cancel := context.WithTimeout(context.Background(), closeTimeout)
	defer cancel()
	select {
	case <-call.Done:
	case <-ctx.Done():
	}
}

func (ln *linuxNotifier) Close() error {
	ln.n.Close()
	return ln.conn.Close()
}
