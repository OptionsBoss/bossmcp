//go:build linux

package sys

import (
	"context"
	"image"
	"image/color"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/trumae/goboss/bossmcp/internal/testbus"
)

type fakeWatcher struct{ registered chan string }

func (w *fakeWatcher) RegisterStatusNotifierItem(service string) *dbus.Error {
	w.registered <- service
	return nil
}

func expectRegistration(t *testing.T, w *fakeWatcher, want string) {
	t.Helper()
	select {
	case got := <-w.registered:
		if got != want {
			t.Fatalf("registered %q, want %q", got, want)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("tray never registered with the watcher")
	}
}

func TestRunTrayLifecycle(t *testing.T) {
	addr := testbus.Start(t)
	itemConn := testbus.Connect(t, addr)
	hostConn := testbus.Connect(t, addr)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	icon := image.NewNRGBA(image.Rect(0, 0, 16, 16))
	done := make(chan error, 1)
	var paused atomic.Bool
	refresh := make(chan struct{}, 1)
	go func() {
		done <- runTray(ctx, itemConn, TrayConfig{
			ID: "bossmcp", Title: "BOSSMCP",
			Icons: []image.Image{icon},
			Menu: []MenuItem{
				{
					LabelFunc: func() string {
						if paused.Load() {
							return "Paused"
						}
						return "Pause"
					},
					Checked: paused.Load,
					OnClick: func() { paused.Store(!paused.Load()); refresh <- struct{}{} },
				},
				{Label: "Sair", OnClick: cancel},
			},
			Refresh: refresh,
		})
	}()

	// Start with no tray host at all (stock GNOME without the
	// AppIndicator extension): wait until the item owns its name, then
	// bring a watcher up and expect the item to find it on its own.
	itemName := ""
	for deadline := time.Now().Add(5 * time.Second); itemName == ""; {
		var names []string
		hostConn.BusObject().Call("org.freedesktop.DBus.ListNames", 0).Store(&names)
		for _, n := range names {
			if strings.HasPrefix(n, "org.kde.StatusNotifierItem-") {
				itemName = n
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("tray item never claimed its bus name")
		}
		time.Sleep(10 * time.Millisecond)
	}

	w := &fakeWatcher{registered: make(chan string, 4)}
	if err := hostConn.Export(w, watcherPath, watcherName); err != nil {
		t.Fatal(err)
	}
	if _, err := hostConn.RequestName(watcherName, dbus.NameFlagDoNotQueue); err != nil {
		t.Fatal(err)
	}
	expectRegistration(t, w, itemName)

	// A host restart (e.g. gnome-shell) forgets every item; the item must
	// re-register with the new owner.
	hostConn.ReleaseName(watcherName)
	if _, err := hostConn.RequestName(watcherName, dbus.NameFlagDoNotQueue); err != nil {
		t.Fatal(err)
	}
	expectRegistration(t, w, itemName)

	item := hostConn.Object(itemName, itemPath)
	var id string
	if err := item.StoreProperty(itemIface+".Id", &id); err != nil || id != "bossmcp" {
		t.Fatalf("Id = %q, %v", id, err)
	}
	var menuObj dbus.ObjectPath
	if err := item.StoreProperty(itemIface+".Menu", &menuObj); err != nil || menuObj != menuPath {
		t.Fatalf("Menu = %q, %v", menuObj, err)
	}
	var pix []pixmap
	if err := item.StoreProperty(itemIface+".IconPixmap", &pix); err != nil {
		t.Fatal(err)
	}
	if len(pix) != 1 || pix[0].W != 16 || pix[0].H != 16 || len(pix[0].Data) != 16*16*4 {
		t.Fatalf("IconPixmap = %d pixmaps, first %dx%d", len(pix), pix[0].W, pix[0].H)
	}

	menu := hostConn.Object(itemName, menuPath)
	var rev uint32
	var layout menuLayout
	if err := menu.Call(menuIface+".GetLayout", 0, int32(0), int32(-1), []string{}).Store(&rev, &layout); err != nil {
		t.Fatal(err)
	}
	if len(layout.Children) != 2 {
		t.Fatalf("root has %d children, want 2", len(layout.Children))
	}
	entry := func(i int) menuLayout {
		t.Helper()
		var l menuLayout
		if err := menu.Call(menuIface+".GetLayout", 0, int32(0), int32(-1), []string{}).Store(&rev, &l); err != nil {
			t.Fatal(err)
		}
		var c menuLayout
		if err := dbus.Store([]any{l.Children[i].Value()}, &c); err != nil {
			t.Fatal(err)
		}
		return c
	}
	toggle := entry(0)
	if toggle.Props["toggle-type"].Value() != "checkmark" || toggle.Props["toggle-state"].Value() != int32(0) || toggle.Props["label"].Value() != "Pause" {
		t.Fatalf("checkbox item = %v", toggle.Props)
	}

	// Clicking the checkbox flips it, and the tray tells the host to
	// redraw with a new revision.
	if err := hostConn.AddMatchSignal(dbus.WithMatchInterface(menuIface), dbus.WithMatchMember("LayoutUpdated")); err != nil {
		t.Fatal(err)
	}
	updates := make(chan *dbus.Signal, 4)
	hostConn.Signal(updates)
	if err := menu.Call(menuIface+".Event", 0, toggle.ID, "clicked", dbus.MakeVariant(""), uint32(0)).Err; err != nil {
		t.Fatal(err)
	}
	select {
	case s := <-updates:
		if s.Body[0].(uint32) <= rev {
			t.Fatalf("LayoutUpdated revision %v not above %d", s.Body[0], rev)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no LayoutUpdated after a change")
	}
	if c := entry(0); c.Props["toggle-state"].Value() != int32(1) || c.Props["label"].Value() != "Paused" {
		t.Fatalf("after click = %v", c.Props)
	}
	child := entry(1)
	if label := child.Props["label"].Value(); label != "Sair" {
		t.Fatalf("menu item label = %v", label)
	}

	// Clicking "Sair" must stop the tray cleanly.
	if err := menu.Call(menuIface+".Event", 0, child.ID, "clicked", dbus.MakeVariant(""), uint32(0)).Err; err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("runTray returned %v, want nil", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("runTray did not return after Sair was clicked")
	}
}

func TestToPixmapsIsStraightAlphaARGB(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 2, 1))
	img.SetNRGBA(0, 0, color.NRGBA{R: 255, A: 255})
	img.SetNRGBA(1, 0, color.NRGBA{G: 200, A: 128})
	got := toPixmaps([]image.Image{img})[0]
	want := []byte{255, 255, 0, 0, 128, 0, 200, 0}
	if got.W != 2 || got.H != 1 || string(got.Data) != string(want) {
		t.Fatalf("got %dx%d %v, want 2x1 %v", got.W, got.H, got.Data, want)
	}
}
