//go:build linux

package notify

import (
	"context"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/OptionsBoss/bossmcp/internal/testbus"
)

const (
	nPath  = dbus.ObjectPath("/org/freedesktop/Notifications")
	nIface = "org.freedesktop.Notifications"
)

// fakeServer is a minimal org.freedesktop.Notifications: it records each
// notification and lets the test play the user.
type fakeServer struct {
	conn    *dbus.Conn
	caps    []string
	sent    chan sent
	closed  chan uint32
	counter uint32
	addr    string
}

type sent struct {
	id      uint32
	summary string
	actions []string
	hints   map[string]dbus.Variant
}

func (f *fakeServer) Notify(app string, replaces uint32, icon, summary, body string, actions []string, hints map[string]dbus.Variant, timeout int32) (uint32, *dbus.Error) {
	f.counter++
	f.sent <- sent{id: f.counter, summary: summary, actions: actions, hints: hints}
	return f.counter, nil
}

func (f *fakeServer) CloseNotification(id uint32) *dbus.Error {
	f.closed <- id
	f.conn.Emit(nPath, nIface+".NotificationClosed", id, uint32(3))
	return nil
}

func (f *fakeServer) GetCapabilities() ([]string, *dbus.Error) { return f.caps, nil }

func (f *fakeServer) GetServerInformation() (string, string, string, string, *dbus.Error) {
	return "fake", "test", "1", "1.2", nil
}

func setup(t *testing.T, caps ...string) (*linuxNotifier, *fakeServer) {
	t.Helper()
	addr := testbus.Start(t)
	srvConn := testbus.Connect(t, addr)
	f := &fakeServer{addr: addr, conn: srvConn, caps: caps, sent: make(chan sent, 4), closed: make(chan uint32, 4)}
	if err := srvConn.Export(f, nPath, nIface); err != nil {
		t.Fatal(err)
	}
	if _, err := srvConn.RequestName(nIface, dbus.NameFlagDoNotQueue); err != nil {
		t.Fatal(err)
	}
	n, err := newOnConn(testbus.Connect(t, addr))
	if err != nil {
		t.Fatal(err)
	}
	return n, f
}

func next(t *testing.T, f *fakeServer) sent {
	t.Helper()
	select {
	case s := <-f.sent:
		return s
	case <-time.After(5 * time.Second):
		t.Fatal("notification never reached the server")
	}
	return sent{}
}

func TestActionInvoked(t *testing.T) {
	n, f := setup(t, "body", "actions")
	if !n.SupportsActions() {
		t.Fatal("SupportsActions = false with an actions-capable server")
	}
	done := make(chan Result, 1)
	go func() {
		r, err := n.Notify(context.Background(), Request{
			Title: "Approve?", Critical: true,
			Actions: []Action{{"approve", "Aprovar"}, {"deny", "Rejeitar"}},
		})
		if err != nil {
			t.Error(err)
		}
		done <- r
	}()
	s := next(t, f)
	if s.summary != "Approve?" || len(s.actions) != 4 || s.actions[0] != "approve" {
		t.Fatalf("server got %+v", s)
	}
	if u, ok := s.hints["urgency"].Value().(byte); !ok || u != 2 {
		t.Fatalf("urgency hint = %v, want critical (2)", s.hints["urgency"])
	}
	// The spec follows a click with NotificationClosed; only the click
	// may count.
	f.conn.Emit(nPath, nIface+".ActionInvoked", s.id, "approve")
	f.conn.Emit(nPath, nIface+".NotificationClosed", s.id, uint32(2))
	select {
	case r := <-done:
		if r.Outcome != ActionInvoked || r.Action != "approve" {
			t.Fatalf("result = %+v, want approve", r)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Notify never returned")
	}
}

func TestDismissed(t *testing.T) {
	n, f := setup(t, "actions")
	done := make(chan Result, 1)
	go func() {
		r, _ := n.Notify(context.Background(), Request{Title: "x"})
		done <- r
	}()
	s := next(t, f)
	f.conn.Emit(nPath, nIface+".NotificationClosed", s.id, uint32(2))
	if r := <-done; r.Outcome != Dismissed {
		t.Fatalf("result = %+v, want Dismissed", r)
	}
}

// When the caller gives up (consent timeout), the notification must be
// taken off the screen, not left with a live "Approve" button.
func TestContextDoneWithdrawsNotification(t *testing.T) {
	n, f := setup(t, "actions")
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	r, err := n.Notify(ctx, Request{Title: "x", Actions: []Action{{"approve", "Aprovar"}}})
	if err != nil || r.Outcome != Expired {
		t.Fatalf("Notify = %+v, %v; want Expired", r, err)
	}
	s := next(t, f)
	select {
	case id := <-f.closed:
		if id != s.id {
			t.Fatalf("closed %d, want %d", id, s.id)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("expired notification was not withdrawn")
	}
}

func TestNoActionsCapability(t *testing.T) {
	n, _ := setup(t, "body")
	if n.SupportsActions() {
		t.Fatal("SupportsActions = true without the actions capability")
	}
}

// Only the notification server may answer: any program in the session can
// emit a signal with its name on it, broadcast or straight to BOSSMCP, and
// one of them may be the very AI client asking for the approval.
func TestForgedApprovalIsIgnored(t *testing.T) {
	n, f := setup(t, "actions")
	forger := testbus.Connect(t, f.addr)
	done := make(chan Result, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	go func() {
		r, _ := n.Notify(ctx, Request{Title: "Approve?", Actions: []Action{{"approve", "Aprovar"}}})
		done <- r
	}()
	s := next(t, f)
	if err := forger.Emit(nPath, nIface+".ActionInvoked", s.id, "approve"); err != nil {
		t.Fatal(err)
	}
	direct := &dbus.Message{Type: dbus.TypeSignal, Headers: map[dbus.HeaderField]dbus.Variant{
		dbus.FieldPath: dbus.MakeVariant(nPath), dbus.FieldInterface: dbus.MakeVariant(nIface),
		dbus.FieldMember: dbus.MakeVariant("ActionInvoked"), dbus.FieldSignature: dbus.MakeVariant(dbus.SignatureOf(uint32(0), "")),
		dbus.FieldDestination: dbus.MakeVariant(n.conn.Names()[0]),
	}, Body: []any{s.id, "approve"}}
	forger.Send(direct, nil)
	select {
	case r := <-done:
		t.Fatalf("a forged signal answered the prompt: %+v", r)
	case <-time.After(500 * time.Millisecond):
	}
	// The person's own answer still counts.
	f.conn.Emit(nPath, nIface+".ActionInvoked", s.id, "deny")
	if r := <-done; r.Action != "deny" {
		t.Fatalf("result = %+v, want deny", r)
	}
}
