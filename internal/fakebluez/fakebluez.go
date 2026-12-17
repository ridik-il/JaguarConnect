// Package fakebluez stands in for bluetoothd's media objects. It exports
// org.bluez.Device1, MediaControl1, MediaTransport1 and MediaPlayer1 objects
// on a D-Bus connection so the BlueZ client can be tested, and the bridge
// run, without Bluetooth hardware. Property names and types follow BlueZ
// 5.66 doc/media-api.txt and doc/device-api.txt.
package fakebluez

import (
	"bufio"
	"context"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/godbus/dbus/v5"

	"github.com/ridik-il/JaguarConnect/internal/player"
)

// D-Bus names used by BlueZ.
const (
	busName        = "org.bluez"
	PlayerIface    = "org.bluez.MediaPlayer1"
	ControlIface   = "org.bluez.MediaControl1"
	TransportIface = "org.bluez.MediaTransport1"
	DeviceIface    = "org.bluez.Device1"
	propsIface     = "org.freedesktop.DBus.Properties"
	objMgrIface    = "org.freedesktop.DBus.ObjectManager"
)

// Bus is a private dbus-daemon.
type Bus struct {
	Addr string
	cmd  *exec.Cmd
	dir  string
}

const busConfig = `<!DOCTYPE busconfig PUBLIC "-//freedesktop//DTD D-Bus Bus Configuration 1.0//EN"
 "http://www.freedesktop.org/standards/dbus/1.0/busconfig.dtd">
<busconfig>
  <type>session</type>
  <listen>unix:path=%s</listen>
  <auth>EXTERNAL</auth>
  <policy context="default">
    <allow send_destination="*" eavesdrop="true"/>
    <allow eavesdrop="true"/>
    <allow own="*"/>
  </policy>
</busconfig>
`

// StartBus starts a private dbus-daemon. It needs the dbus-daemon binary.
func StartBus(ctx context.Context) (*Bus, error) {
	dir, err := os.MkdirTemp("", "jaguarconnect-bus-")
	if err != nil {
		return nil, err
	}
	conf := filepath.Join(dir, "bus.conf")
	if err := os.WriteFile(conf, fmt.Appendf(nil, busConfig, filepath.Join(dir, "socket")), 0o600); err != nil {
		_ = os.RemoveAll(dir)
		return nil, err
	}
	cmd := exec.CommandContext(ctx, "dbus-daemon", "--nofork", "--print-address", "--config-file="+conf)
	out, err := cmd.StdoutPipe()
	if err != nil {
		_ = os.RemoveAll(dir)
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		_ = os.RemoveAll(dir)
		return nil, err
	}
	addr, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		_ = os.RemoveAll(dir)
		return nil, fmt.Errorf("dbus-daemon address: %w", err)
	}
	return &Bus{Addr: strings.TrimSpace(addr), cmd: cmd, dir: dir}, nil
}

// Close stops the daemon. Connections to it see EOF.
func (b *Bus) Close() error {
	_ = b.cmd.Process.Kill()
	_ = b.cmd.Wait()
	return os.RemoveAll(b.dir)
}

type props = map[string]dbus.Variant

// Fake owns the org.bluez name on a connection and serves its objects.
type Fake struct {
	conn *dbus.Conn

	mu       sync.Mutex
	objects  map[dbus.ObjectPath]map[string]props
	calls    []string
	playlist []player.Track
	cursor   int
}

// Start claims org.bluez on conn and exports an empty object tree.
func Start(conn *dbus.Conn) (*Fake, error) {
	f := &Fake{conn: conn, objects: map[dbus.ObjectPath]map[string]props{}}
	if err := conn.Export(objectManager{f}, "/", objMgrIface); err != nil {
		return nil, err
	}
	reply, err := conn.RequestName(busName, dbus.NameFlagDoNotQueue)
	if err != nil {
		return nil, err
	}
	if reply != dbus.RequestNameReplyPrimaryOwner {
		return nil, fmt.Errorf("%s already owned", busName)
	}
	return f, nil
}

// Close releases org.bluez, as bluetoothd exiting would.
func (f *Fake) Close() error {
	_, err := f.conn.ReleaseName(busName)
	return err
}

// TrackDict encodes t the way BlueZ encodes the MediaPlayer1 Track property.
func TrackDict(t player.Track) map[string]dbus.Variant {
	d := map[string]dbus.Variant{
		"Title":  dbus.MakeVariant(t.Title),
		"Artist": dbus.MakeVariant(t.Artist),
		"Album":  dbus.MakeVariant(t.Album),
	}
	if t.Duration > 0 {
		d["Duration"] = dbus.MakeVariant(uint32(t.Duration.Milliseconds()))
	}
	if t.Number > 0 {
		d["TrackNumber"] = dbus.MakeVariant(t.Number)
	}
	return d
}

// add exports iface at p with its properties and announces it.
func (f *Fake) add(p dbus.ObjectPath, iface string, pr props) error {
	if iface == PlayerIface || iface == ControlIface {
		if err := f.conn.Export(methods{f, p}, p, iface); err != nil {
			return err
		}
	}
	if err := f.conn.Export(properties{f, p}, p, propsIface); err != nil {
		return err
	}
	f.mu.Lock()
	if f.objects[p] == nil {
		f.objects[p] = map[string]props{}
	}
	f.objects[p][iface] = maps.Clone(pr)
	f.mu.Unlock()
	return f.conn.Emit("/", objMgrIface+".InterfacesAdded", p, map[string]props{iface: pr})
}

// AddDevice adds a phone: Device1 and MediaControl1 at p.
func (f *Fake) AddDevice(p dbus.ObjectPath, connected bool) error {
	if err := f.add(p, DeviceIface, props{
		"Connected": dbus.MakeVariant(connected),
		"Paired":    dbus.MakeVariant(true),
		"Trusted":   dbus.MakeVariant(true),
		"Name":      dbus.MakeVariant("Fake iPhone"),
	}); err != nil {
		return err
	}
	return f.add(p, ControlIface, props{"Connected": dbus.MakeVariant(connected)})
}

// SetDeviceConnected changes Device1.Connected and MediaControl1.Connected.
func (f *Fake) SetDeviceConnected(p dbus.ObjectPath, connected bool) error {
	if err := f.Set(p, DeviceIface, "Connected", connected); err != nil {
		return err
	}
	return f.Set(p, ControlIface, "Connected", connected)
}

// AddTransport adds an A2DP MediaTransport1 for device in the given State
// ("idle", "pending" or "active").
func (f *Fake) AddTransport(p, device dbus.ObjectPath, state string) error {
	return f.add(p, TransportIface, props{
		"Device": dbus.MakeVariant(device),
		"UUID":   dbus.MakeVariant("0000110a-0000-1000-8000-00805f9b34fb"), // A2DP source
		"State":  dbus.MakeVariant(state),
	})
}

// AddPlayer adds a MediaPlayer1. Its Device is the parent path, as in
// BlueZ (/org/bluez/hci0/dev_XX/playerN).
func (f *Fake) AddPlayer(p dbus.ObjectPath, t player.Track, st player.Status) error {
	return f.add(p, PlayerIface, props{
		"Track":    dbus.MakeVariant(TrackDict(t)),
		"Status":   dbus.MakeVariant(string(st)),
		"Position": dbus.MakeVariant(uint32(0)),
		"Name":     dbus.MakeVariant("Fake Phone"),
		"Device":   dbus.MakeVariant(dbus.ObjectPath(path.Dir(string(p)))),
	})
}

// Remove unexports every interface at p and announces the removal.
func (f *Fake) Remove(p dbus.ObjectPath) error {
	f.mu.Lock()
	ifaces := slices.Sorted(maps.Keys(f.objects[p]))
	delete(f.objects, p)
	f.mu.Unlock()
	for _, iface := range ifaces {
		_ = f.conn.Export(nil, p, iface)
	}
	_ = f.conn.Export(nil, p, propsIface)
	return f.conn.Emit("/", objMgrIface+".InterfacesRemoved", p, ifaces)
}

// Set sets a property to any value, well-formed or not, and emits
// PropertiesChanged.
func (f *Fake) Set(p dbus.ObjectPath, iface, name string, value any) error {
	v := dbus.MakeVariant(value)
	f.mu.Lock()
	if pr, ok := f.objects[p][iface]; ok {
		pr[name] = v
	}
	f.mu.Unlock()
	return f.conn.Emit(p, propsIface+".PropertiesChanged", iface, props{name: v}, []string{})
}

// SetProperty sets a MediaPlayer1 property.
func (f *Fake) SetProperty(p dbus.ObjectPath, name string, value any) error {
	return f.Set(p, PlayerIface, name, value)
}

// Invalidate drops a MediaPlayer1 property and announces it as invalidated.
func (f *Fake) Invalidate(p dbus.ObjectPath, name string) error {
	f.mu.Lock()
	delete(f.objects[p][PlayerIface], name)
	f.mu.Unlock()
	return f.conn.Emit(p, propsIface+".PropertiesChanged", PlayerIface, props{}, []string{name})
}

// SetPlaylist sets the tracks that Next and Previous step through.
func (f *Fake) SetPlaylist(tracks []player.Track) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.playlist = tracks
	f.cursor = 0
}

// Calls returns the methods called so far, as "path.Method".
func (f *Fake) Calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

// call records a method call and, on a player, changes its state the way
// a phone would.
func (f *Fake) call(p dbus.ObjectPath, method string) *dbus.Error {
	f.mu.Lock()
	f.calls = append(f.calls, string(p)+"."+method)
	_, isPlayer := f.objects[p][PlayerIface]
	var status string
	var track *player.Track
	switch method {
	case "Play":
		status = string(player.StatusPlaying)
	case "Pause":
		status = string(player.StatusPaused)
	case "Next", "Previous":
		if n := len(f.playlist); n > 0 {
			step := 1
			if method == "Previous" {
				step = n - 1
			}
			f.cursor = (f.cursor + step) % n
			track = &f.playlist[f.cursor]
		}
	}
	f.mu.Unlock()
	if !isPlayer {
		return nil
	}

	var err error
	if status != "" {
		err = f.SetProperty(p, "Status", status)
	}
	if track != nil && err == nil {
		err = f.SetProperty(p, "Track", TrackDict(*track))
		if err == nil {
			err = f.SetProperty(p, "Position", uint32(0))
		}
	}
	if err != nil {
		return dbus.MakeFailedError(err)
	}
	return nil
}

// methods serves MediaPlayer1 and the deprecated MediaControl1 methods.
type methods struct {
	f *Fake
	p dbus.ObjectPath
}

func (m methods) Play() *dbus.Error     { return m.f.call(m.p, "Play") }
func (m methods) Pause() *dbus.Error    { return m.f.call(m.p, "Pause") }
func (m methods) Stop() *dbus.Error     { return m.f.call(m.p, "Stop") }
func (m methods) Next() *dbus.Error     { return m.f.call(m.p, "Next") }
func (m methods) Previous() *dbus.Error { return m.f.call(m.p, "Previous") }

type properties struct {
	f *Fake
	p dbus.ObjectPath
}

func (pr properties) Get(iface, name string) (dbus.Variant, *dbus.Error) {
	pr.f.mu.Lock()
	defer pr.f.mu.Unlock()
	v, ok := pr.f.objects[pr.p][iface][name]
	if !ok {
		return dbus.Variant{}, dbus.NewError("org.freedesktop.DBus.Error.InvalidArgs", []any{"no such property " + name})
	}
	return v, nil
}

func (pr properties) GetAll(iface string) (map[string]dbus.Variant, *dbus.Error) {
	pr.f.mu.Lock()
	defer pr.f.mu.Unlock()
	if all := maps.Clone(pr.f.objects[pr.p][iface]); all != nil {
		return all, nil
	}
	return props{}, nil
}

type objectManager struct{ f *Fake }

func (o objectManager) GetManagedObjects() (map[dbus.ObjectPath]map[string]map[string]dbus.Variant, *dbus.Error) {
	o.f.mu.Lock()
	defer o.f.mu.Unlock()
	objs := map[dbus.ObjectPath]map[string]map[string]dbus.Variant{}
	for p, ifaces := range o.f.objects {
		objs[p] = map[string]props{}
		for iface, pr := range ifaces {
			objs[p][iface] = maps.Clone(pr)
		}
	}
	return objs, nil
}
