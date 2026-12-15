//go:build linux

package notify

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"sync"

	"github.com/esiqveland/notify"
	"github.com/godbus/dbus/v5"
)

const (
	busName = "org.freedesktop.Notifications"
	busPath = dbus.ObjectPath("/org/freedesktop/Notifications")
)

type linuxNotifier struct {
	conn    *dbus.Conn
	actions bool
	signals chan *dbus.Signal

	mu      sync.Mutex
	waiting map[uint32]waiter
}

// waiter is one notification on screen: where its answer goes, and the bus
// connection of the server showing it, the only one whose answer counts.
type waiter struct {
	ch     chan Result
	server string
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
	ln := &linuxNotifier{conn: conn, waiting: map[uint32]waiter{}, signals: make(chan *dbus.Signal, 16)}
	caps, err := notify.GetCapabilities(conn)
	if err != nil {
		return nil, fmt.Errorf("notify: no notification server: %w", err)
	}
	ln.actions = slices.Contains(caps, "actions")
	if err := conn.AddMatchSignal(dbus.WithMatchObjectPath(busPath), dbus.WithMatchInterface(busName)); err != nil {
		return nil, fmt.Errorf("notify: listening for answers: %w", err)
	}
	conn.Signal(ln.signals)
	go func() {
		// Closed with the connection.
		for s := range ln.signals {
			ln.handle(s)
		}
	}()
	return ln, nil
}

// handle reads the server's two signals. The notify library has a loop for
// this, but it hands over the signal without its sender, and any program
// in the session can emit an ActionInvoked "approve" -- an AI client with a
// shell could approve its own order. The bus daemon fills the sender in,
// so it can't be forged.
func (ln *linuxNotifier) handle(s *dbus.Signal) {
	if s == nil || s.Path != busPath || len(s.Body) < 2 {
		return
	}
	id, ok := s.Body[0].(uint32)
	if !ok {
		return
	}
	switch s.Name {
	case busName + ".ActionInvoked":
		if key, ok := s.Body[1].(string); ok {
			ln.deliver(s.Sender, id, Result{Outcome: ActionInvoked, Action: key})
		}
	case busName + ".NotificationClosed":
		out := Expired
		if reason, _ := s.Body[1].(uint32); notify.Reason(reason) == notify.ReasonDismissedByUser {
			out = Dismissed
		}
		ln.deliver(s.Sender, id, Result{Outcome: out})
	}
}

// deliver hands a signal to whoever is waiting on that notification, if it
// came from the server showing it. The spec sends ActionInvoked and then
// NotificationClosed for the same click; only the first one counts, the
// buffered channel and delete drop the rest.
func (ln *linuxNotifier) deliver(sender string, id uint32, r Result) {
	ln.mu.Lock()
	w, ok := ln.waiting[id]
	if ok && w.server != sender {
		ln.mu.Unlock()
		slog.Warn("ignored a notification answer that didn't come from the notification server", "sender", sender, "id", id)
		return
	}
	delete(ln.waiting, id)
	ln.mu.Unlock()
	if ok {
		w.ch <- r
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
	id, err := notify.SendNotification(ln.conn, note)
	if err == nil {
		// Asked after sending: the send may be what starts the server.
		var server string
		if err = ln.conn.BusObject().Call("org.freedesktop.DBus.GetNameOwner", 0, busName).Store(&server); err == nil {
			ln.waiting[id] = waiter{ch: ch, server: server}
		}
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
	call := ln.conn.Object(busName, busPath).
		Go("org.freedesktop.Notifications.CloseNotification", 0, nil, id)
	ctx, cancel := context.WithTimeout(context.Background(), closeTimeout)
	defer cancel()
	select {
	case <-call.Done:
	case <-ctx.Done():
	}
}

func (ln *linuxNotifier) Close() error {
	return ln.conn.Close()
}
