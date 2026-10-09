//go:build linux

package sys

import (
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"log/slog"
	"os"
	"sync/atomic"

	"github.com/godbus/dbus/v5"
	"github.com/godbus/dbus/v5/introspect"
	"github.com/godbus/dbus/v5/prop"
)

// The tray is a StatusNotifierItem (the freedesktop/KDE spec GNOME's
// AppIndicator extension, KDE Plasma, XFCE and most bars implement) with a
// com.canonical.dbusmenu menu, spoken directly over the session bus with
// godbus. PROMPT.md Q1 chose this over fyne-io/systray specifically to
// keep CGO_ENABLED=0 on Linux too: no GTK, no libappindicator.
const (
	watcherName  = "org.kde.StatusNotifierWatcher"
	watcherPath  = dbus.ObjectPath("/StatusNotifierWatcher")
	itemIface    = "org.kde.StatusNotifierItem"
	itemPath     = dbus.ObjectPath("/StatusNotifierItem")
	menuIface    = "com.canonical.dbusmenu"
	menuPath     = dbus.ObjectPath("/MenuBar")
	propsIface   = "org.freedesktop.DBus.Properties"
	nameOwnerSig = "org.freedesktop.DBus.NameOwnerChanged"
)

// TrayNeedsMainThread: see tray_darwin.go. The D-Bus tray runs on any
// goroutine, leaving the main thread to GTK's windows.
const TrayNeedsMainThread = false

// RunTray shows the tray icon on the session bus until ctx is done. A
// missing tray host (stock GNOME without the AppIndicator extension) is
// not an error: the item stays exported and registers itself as soon as
// a StatusNotifierWatcher appears, so the daemon never has to restart for
// the icon to show up.
func RunTray(ctx context.Context, cfg TrayConfig) error {
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return fmt.Errorf("sys: connecting to session bus: %w", err)
	}
	defer conn.Close()
	return runTray(ctx, conn, cfg)
}

// runTray takes the connection as a parameter so tests can drive it on a
// private dbus-daemon instead of the developer's real session bus (where
// it would put a stray icon in their actual panel).
func runTray(ctx context.Context, conn *dbus.Conn, cfg TrayConfig) error {
	// The spec's naming convention; the PID suffix keeps two running
	// instances from colliding on the bus.
	name := fmt.Sprintf("org.kde.StatusNotifierItem-%d-1", os.Getpid())
	reply, err := conn.RequestName(name, dbus.NameFlagDoNotQueue)
	if err != nil {
		return fmt.Errorf("sys: requesting bus name: %w", err)
	}
	if reply != dbus.RequestNameReplyPrimaryOwner {
		return fmt.Errorf("sys: bus name %s already taken", name)
	}
	defer conn.ReleaseName(name)

	if err := exportItem(conn, cfg); err != nil {
		return err
	}
	menu, err := exportMenu(conn, cfg.Menu)
	if err != nil {
		return err
	}

	// Subscribe before the first registration attempt, so a watcher that
	// starts in between can't be missed.
	if err := conn.AddMatchSignal(
		dbus.WithMatchInterface("org.freedesktop.DBus"),
		dbus.WithMatchMember("NameOwnerChanged"),
		dbus.WithMatchArg(0, watcherName),
	); err != nil {
		return fmt.Errorf("sys: watching for tray host: %w", err)
	}
	sigs := make(chan *dbus.Signal, 8)
	conn.Signal(sigs)
	defer conn.RemoveSignal(sigs)

	if err := register(conn, name); err != nil {
		slog.Warn("no system tray host yet; icon will appear once one starts", "err", err)
	}
	if cfg.OnReady != nil {
		cfg.OnReady()
	}

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-cfg.Refresh:
			menu.refresh()
		case s, ok := <-sigs:
			if !ok {
				return errors.New("sys: session bus connection closed")
			}
			// Body is (name, oldOwner, newOwner); a non-empty newOwner
			// means a watcher (re)started -- e.g. gnome-shell restarted
			// -- and has forgotten every item registered with the old one.
			if s.Name != nameOwnerSig || len(s.Body) != 3 {
				continue
			}
			if newOwner, _ := s.Body[2].(string); newOwner != "" {
				if err := register(conn, name); err != nil {
					slog.Warn("registering with system tray host", "err", err)
				}
			}
		}
	}
}

func register(conn *dbus.Conn, name string) error {
	return conn.Object(watcherName, watcherPath).
		Call(watcherName+".RegisterStatusNotifierItem", 0, name).Err
}

// pixmap is the spec's (iiay) icon: width, height, ARGB32 in network byte
// order.
type pixmap struct {
	W, H int32
	Data []byte
}

// tooltip is the spec's (sa(iiay)ss): icon name, icon pixmaps, title,
// description.
type tooltip struct {
	IconName    string
	IconPixmap  []pixmap
	Title, Text string
}

func toPixmaps(imgs []image.Image) []pixmap {
	out := make([]pixmap, 0, len(imgs))
	for _, img := range imgs {
		b := img.Bounds()
		data := make([]byte, 0, b.Dx()*b.Dy()*4)
		for y := b.Min.Y; y < b.Max.Y; y++ {
			for x := b.Min.X; x < b.Max.X; x++ {
				// ARGB32 here is straight (non-premultiplied) alpha.
				c := color.NRGBAModel.Convert(img.At(x, y)).(color.NRGBA)
				data = append(data, c.A, c.R, c.G, c.B)
			}
		}
		out = append(out, pixmap{W: int32(b.Dx()), H: int32(b.Dy()), Data: data})
	}
	return out
}

// sniItem's methods are the StatusNotifierItem interface. All four are
// no-ops: ItemIsMenu tells the host a click means "open the menu", which
// it handles itself via the dbusmenu object.
type sniItem struct{}

func (sniItem) Activate(x, y int32) *dbus.Error                    { return nil }
func (sniItem) SecondaryActivate(x, y int32) *dbus.Error           { return nil }
func (sniItem) ContextMenu(x, y int32) *dbus.Error                 { return nil }
func (sniItem) Scroll(delta int32, orientation string) *dbus.Error { return nil }

func exportItem(conn *dbus.Conn, cfg TrayConfig) error {
	pix := toPixmaps(cfg.Icons)
	props, err := prop.Export(conn, itemPath, prop.Map{itemIface: {
		"Category":   {Value: "ApplicationStatus", Emit: prop.EmitConst},
		"Id":         {Value: cfg.ID, Emit: prop.EmitConst},
		"Title":      {Value: cfg.Title, Emit: prop.EmitConst},
		"Status":     {Value: "Active", Emit: prop.EmitConst},
		"IconName":   {Value: "", Emit: prop.EmitConst},
		"IconPixmap": {Value: pix, Emit: prop.EmitConst},
		"ToolTip":    {Value: tooltip{IconPixmap: pix, Title: cfg.Title}, Emit: prop.EmitConst},
		"ItemIsMenu": {Value: true, Emit: prop.EmitConst},
		"Menu":       {Value: menuPath, Emit: prop.EmitConst},
	}})
	if err != nil {
		return fmt.Errorf("sys: exporting tray item properties: %w", err)
	}
	if err := conn.Export(sniItem{}, itemPath, itemIface); err != nil {
		return fmt.Errorf("sys: exporting tray item: %w", err)
	}
	return exportIntrospection(conn, itemPath, itemIface, sniItem{}, props)
}

// exportIntrospection is optional per the spec but lets `busctl
// introspect` and hosts that build their proxy from introspection data see
// the object at all.
func exportIntrospection(conn *dbus.Conn, path dbus.ObjectPath, iface string, v any, props *prop.Properties) error {
	node := &introspect.Node{
		Name: string(path),
		Interfaces: []introspect.Interface{
			introspect.IntrospectData,
			prop.IntrospectData,
			{Name: iface, Methods: introspect.Methods(v), Properties: props.Introspection(iface)},
		},
	}
	if err := conn.Export(introspect.NewIntrospectable(node), path, "org.freedesktop.DBus.Introspectable"); err != nil {
		return fmt.Errorf("sys: exporting introspection for %s: %w", path, err)
	}
	return nil
}

// menuLayout is dbusmenu's recursive (ia{sv}av) node; each child is a
// variant wrapping another menuLayout.
type menuLayout struct {
	ID       int32
	Props    map[string]dbus.Variant
	Children []dbus.Variant
}

type menuItemProps struct {
	ID    int32
	Props map[string]dbus.Variant
}

type menuEvent struct {
	ID        int32
	EventID   string
	Data      dbus.Variant
	Timestamp uint32
}

// dbusMenu serves a flat menu: id 0 is the root, item i of the config is
// id i+1. The set of items never changes; labels and checkboxes are read
// from the item's funcs on every request, and refresh bumps the layout
// revision and emits LayoutUpdated so the host asks again.
type dbusMenu struct {
	items    []MenuItem
	conn     *dbus.Conn
	revision atomic.Uint32
}

func (m *dbusMenu) refresh() {
	rev := m.revision.Add(1)
	if err := m.conn.Emit(menuPath, menuIface+".LayoutUpdated", rev, int32(0)); err != nil {
		slog.Debug("tray: emitting LayoutUpdated", "err", err)
	}
}

func (m *dbusMenu) itemProps(id int32) (map[string]dbus.Variant, bool) {
	if id == 0 {
		return map[string]dbus.Variant{"children-display": dbus.MakeVariant("submenu")}, true
	}
	if id < 1 || int(id) > len(m.items) {
		return nil, false
	}
	it := m.items[id-1]
	label := it.Label
	if it.LabelFunc != nil {
		label = it.LabelFunc()
	}
	props := map[string]dbus.Variant{
		"label":   dbus.MakeVariant(label),
		"enabled": dbus.MakeVariant(true),
		"visible": dbus.MakeVariant(true),
	}
	if it.Checked != nil {
		state := int32(0)
		if it.Checked() {
			state = 1
		}
		props["toggle-type"] = dbus.MakeVariant("checkmark")
		props["toggle-state"] = dbus.MakeVariant(state)
	}
	return props, true
}

func unknownItem(id int32) *dbus.Error {
	return dbus.MakeFailedError(fmt.Errorf("unknown menu item %d", id))
}

func (m *dbusMenu) GetLayout(parentID, depth int32, names []string) (uint32, menuLayout, *dbus.Error) {
	props, ok := m.itemProps(parentID)
	if !ok {
		return 0, menuLayout{}, unknownItem(parentID)
	}
	layout := menuLayout{ID: parentID, Props: props, Children: []dbus.Variant{}}
	if parentID == 0 && depth != 0 {
		for i := range m.items {
			id := int32(i + 1)
			p, _ := m.itemProps(id)
			layout.Children = append(layout.Children,
				dbus.MakeVariant(menuLayout{ID: id, Props: p, Children: []dbus.Variant{}}))
		}
	}
	return m.revision.Load(), layout, nil
}

func (m *dbusMenu) GetGroupProperties(ids []int32, names []string) ([]menuItemProps, *dbus.Error) {
	if len(ids) == 0 { // the spec's "all items"
		for i := 0; i <= len(m.items); i++ {
			ids = append(ids, int32(i))
		}
	}
	out := []menuItemProps{}
	for _, id := range ids {
		if p, ok := m.itemProps(id); ok {
			out = append(out, menuItemProps{ID: id, Props: p})
		}
	}
	return out, nil
}

func (m *dbusMenu) GetProperty(id int32, name string) (dbus.Variant, *dbus.Error) {
	props, ok := m.itemProps(id)
	if !ok {
		return dbus.Variant{}, unknownItem(id)
	}
	v, ok := props[name]
	if !ok {
		return dbus.Variant{}, dbus.MakeFailedError(fmt.Errorf("menu item %d has no property %q", id, name))
	}
	return v, nil
}

func (m *dbusMenu) Event(id int32, eventID string, data dbus.Variant, timestamp uint32) *dbus.Error {
	if _, ok := m.itemProps(id); !ok {
		return unknownItem(id)
	}
	if eventID == "clicked" && id > 0 {
		if f := m.items[id-1].OnClick; f != nil {
			go f()
		}
	}
	return nil
}

func (m *dbusMenu) EventGroup(events []menuEvent) ([]int32, *dbus.Error) {
	idErrors := []int32{}
	for _, e := range events {
		if err := m.Event(e.ID, e.EventID, e.Data, e.Timestamp); err != nil {
			idErrors = append(idErrors, e.ID)
		}
	}
	return idErrors, nil
}

func (m *dbusMenu) AboutToShow(id int32) (bool, *dbus.Error) { return false, nil }

func (m *dbusMenu) AboutToShowGroup(ids []int32) ([]int32, []int32, *dbus.Error) {
	return []int32{}, []int32{}, nil
}

func exportMenu(conn *dbus.Conn, items []MenuItem) (*dbusMenu, error) {
	menu := &dbusMenu{items: items, conn: conn}
	menu.revision.Store(1)
	props, err := prop.Export(conn, menuPath, prop.Map{menuIface: {
		"Version":       {Value: uint32(3), Emit: prop.EmitConst},
		"TextDirection": {Value: "ltr", Emit: prop.EmitConst},
		"Status":        {Value: "normal", Emit: prop.EmitConst},
		"IconThemePath": {Value: []string{}, Emit: prop.EmitConst},
	}})
	if err != nil {
		return nil, fmt.Errorf("sys: exporting menu properties: %w", err)
	}
	if err := conn.Export(menu, menuPath, menuIface); err != nil {
		return nil, fmt.Errorf("sys: exporting menu: %w", err)
	}
	return menu, exportIntrospection(conn, menuPath, menuIface, menu, props)
}
