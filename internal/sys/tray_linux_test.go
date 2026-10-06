//go:build linux

package sys

import (
	"bufio"
	"context"
	"image"
	"image/color"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

// privateBus starts a throwaway dbus-daemon with service activation
// disabled (no <servicedir>), so the test never touches the developer's
// real session bus or panel, and a call to an unowned name fails fast
// instead of auto-starting some installed service.
func privateBus(t *testing.T) string {
	t.Helper()
	bin, err := exec.LookPath("dbus-daemon")
	if err != nil {
		t.Skip("dbus-daemon not installed")
	}
	dir := t.TempDir()
	cfg := filepath.Join(dir, "bus.conf")
	conf := `<!DOCTYPE busconfig PUBLIC "-//freedesktop//DTD D-Bus Bus Configuration 1.0//EN"
 "http://www.freedesktop.org/standards/dbus/1.0/busconfig.dtd">
<busconfig>
  <type>session</type>
  <listen>unix:dir=` + dir + `</listen>
  <auth>EXTERNAL</auth>
  <policy context="default">
    <allow send_destination="*" eavesdrop="true"/>
    <allow eavesdrop="true"/>
    <allow own="*"/>
  </policy>
</busconfig>`
	if err := os.WriteFile(cfg, []byte(conf), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin, "--config-file="+cfg, "--nofork", "--print-address=1")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })
	addr, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatalf("reading dbus-daemon address: %v", err)
	}
	return strings.TrimSpace(addr)
}

func connect(t *testing.T, addr string) *dbus.Conn {
	t.Helper()
	conn, err := dbus.Connect(addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}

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
	addr := privateBus(t)
	itemConn := connect(t, addr)
	hostConn := connect(t, addr)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	icon := image.NewNRGBA(image.Rect(0, 0, 16, 16))
	done := make(chan error, 1)
	go func() {
		done <- runTray(ctx, itemConn, TrayConfig{
			ID: "bossmcp", Title: "BOSSMCP",
			Icons: []image.Image{icon},
			Menu:  []MenuItem{{Label: "Sair", OnClick: cancel}},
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
	if len(layout.Children) != 1 {
		t.Fatalf("root has %d children, want 1", len(layout.Children))
	}
	var child menuLayout
	if err := dbus.Store([]any{layout.Children[0].Value()}, &child); err != nil {
		t.Fatal(err)
	}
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
