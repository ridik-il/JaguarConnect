// Package bluez follows the phone's media player through BlueZ
// (org.bluez.MediaPlayer1 over D-Bus) and sends playback commands to it.
package bluez

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/ridik-il/JaguarConnect/internal/player"
)

const (
	busName        = "org.bluez"
	playerIface    = "org.bluez.MediaPlayer1"
	controlIface   = "org.bluez.MediaControl1"
	transportIface = "org.bluez.MediaTransport1"
	deviceIface    = "org.bluez.Device1"
	propsIface     = "org.freedesktop.DBus.Properties"
	objMgrIface    = "org.freedesktop.DBus.ObjectManager"

	redialDelay = 2 * time.Second
	callTimeout = 5 * time.Second

	// unknownMs is AVRCP's "not known" for a song length or position.
	// BlueZ passes it on unchanged.
	unknownMs = 0xFFFFFFFF
)

// ErrNoPlayer is returned by commands when no phone media player is known.
var ErrNoPlayer = errors.New("no Bluetooth media player")

// Client keeps a player.State in step with the current BlueZ media player.
type Client struct {
	dial func() (*dbus.Conn, error)
	st   *player.State

	mu      sync.Mutex
	conn    *dbus.Conn
	current dbus.ObjectPath // MediaPlayer1 being followed
	control dbus.ObjectPath // device with MediaControl1, used when there is no player
}

// NewClient returns a client that connects with dial, normally
// dbus.ConnectSystemBus.
func NewClient(dial func() (*dbus.Conn, error), st *player.State) *Client {
	return &Client{dial: dial, st: st}
}

// Run follows BlueZ until ctx ends, redialling when the bus connection drops.
func (c *Client) Run(ctx context.Context) {
	for {
		err := c.watch(ctx)
		c.setPlayer(nil, "", "")
		if ctx.Err() != nil {
			return
		}
		c.st.Logf("bluez", "D-Bus: %v; retrying in %v", err, redialDelay)
		select {
		case <-ctx.Done():
			return
		case <-time.After(redialDelay):
		}
	}
}

// watch handles one bus connection until it closes or ctx ends.
func (c *Client) watch(ctx context.Context) error {
	conn, err := c.dial()
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()

	matches := [][]dbus.MatchOption{
		{dbus.WithMatchSender(busName), dbus.WithMatchInterface(propsIface), dbus.WithMatchMember("PropertiesChanged")},
		{dbus.WithMatchSender(busName), dbus.WithMatchInterface(objMgrIface)},
		{dbus.WithMatchInterface("org.freedesktop.DBus"), dbus.WithMatchMember("NameOwnerChanged"), dbus.WithMatchArg(0, busName)},
	}
	for _, m := range matches {
		if err := conn.AddMatchSignal(m...); err != nil {
			return err
		}
	}
	signals := make(chan *dbus.Signal, 64)
	conn.Signal(signals)
	c.sync(ctx, conn)

	for {
		select {
		case <-ctx.Done():
			return nil
		case sig, ok := <-signals:
			if !ok {
				return errors.New("connection closed")
			}
			c.handle(ctx, conn, sig)
		}
	}
}

func (c *Client) currentPath() dbus.ObjectPath {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.current
}

// handle reacts to one signal. Bodies with unexpected types are ignored.
// Changes to the player being followed are applied; changes to devices,
// transports or the set of objects make the client choose again. Signals
// from any other player are stale and dropped.
func (c *Client) handle(ctx context.Context, conn *dbus.Conn, sig *dbus.Signal) {
	switch sig.Name {
	case propsIface + ".PropertiesChanged":
		if len(sig.Body) < 3 {
			return
		}
		iface, _ := sig.Body[0].(string)
		changed, _ := sig.Body[1].(map[string]dbus.Variant)
		invalidated, _ := sig.Body[2].([]string)
		switch iface {
		case playerIface:
			if sig.Path != c.currentPath() {
				return
			}
			c.apply(changed)
			if len(invalidated) > 0 {
				c.refresh(ctx, conn, sig.Path)
			}
		case transportIface, deviceIface, controlIface:
			_, state := changed["State"]
			_, connected := changed["Connected"]
			_, addressed := changed["Player"]
			if state || connected || addressed {
				c.sync(ctx, conn)
			}
		}
	case objMgrIface + ".InterfacesAdded", objMgrIface + ".InterfacesRemoved":
		c.sync(ctx, conn)
	case "org.freedesktop.DBus.NameOwnerChanged":
		c.st.Logf("bluez", "bluetoothd restarted or stopped")
		c.sync(ctx, conn)
	}
}

// refresh re-reads all properties of the player after some were invalidated.
func (c *Client) refresh(ctx context.Context, conn *dbus.Conn, path dbus.ObjectPath) {
	var all map[string]dbus.Variant
	if err := conn.Object(busName, path).CallWithContext(ctx, propsIface+".GetAll", 0, playerIface).Store(&all); err != nil {
		c.st.Logf("bluez", "re-read player: %v", err)
		return
	}
	if _, ok := all["Track"]; !ok {
		c.st.SetTrack(player.Track{})
	}
	c.apply(all)
}

// sync asks BlueZ for its objects and chooses the player to follow: the
// one whose device has an A2DP transport that is streaming, then one whose
// device is connected, then its device's addressed player (BlueZ stops
// updating the others), then one that is playing, then the lowest path.
// Players of a device known to be disconnected are skipped. With no player,
// a connected device's MediaControl1 is kept for commands.
func (c *Client) sync(ctx context.Context, conn *dbus.Conn) {
	var objs map[dbus.ObjectPath]map[string]map[string]dbus.Variant
	err := conn.Object(busName, "/").CallWithContext(ctx, objMgrIface+".GetManagedObjects", 0).Store(&objs)
	if err != nil {
		c.st.Logf("bluez", "list objects: %v", err)
		c.setPlayer(conn, "", "")
		return
	}
	streaming := map[dbus.ObjectPath]bool{}
	for _, ifaces := range objs {
		if t, ok := ifaces[transportIface]; ok {
			dev, _ := t["Device"].Value().(dbus.ObjectPath)
			state, _ := t["State"].Value().(string)
			if state == "active" || state == "pending" {
				streaming[dev] = true
			}
		}
	}
	connected := func(dev dbus.ObjectPath) (known, yes bool) {
		d, ok := objs[dev][deviceIface]
		if !ok {
			return false, false
		}
		v, ok := d["Connected"].Value().(bool)
		return ok, v
	}
	score := func(p dbus.ObjectPath) int {
		pl := objs[p][playerIface]
		dev, _ := pl["Device"].Value().(dbus.ObjectPath)
		n := 0
		if streaming[dev] {
			n += 8
		}
		if _, yes := connected(dev); yes {
			n += 4
		}
		if objs[dev][controlIface]["Player"].Value() == p {
			n += 2
		}
		if pl["Status"].Value() == string(player.StatusPlaying) {
			n++
		}
		return n
	}

	var best, control dbus.ObjectPath
	for p, ifaces := range objs {
		if ctl, ok := ifaces[controlIface]; ok && ctl["Connected"].Value() == true && (control == "" || p < control) {
			control = p
		}
		pl, ok := ifaces[playerIface]
		if !ok {
			continue
		}
		dev, _ := pl["Device"].Value().(dbus.ObjectPath)
		if known, yes := connected(dev); known && !yes {
			continue
		}
		if best == "" || score(p) > score(best) || score(p) == score(best) && p < best {
			best = p
		}
	}
	// Only a newly chosen player is read in full: BlueZ updates Position on
	// events only, so re-reading it for the same player would jump back.
	if c.setPlayer(conn, best, control) && best != "" {
		if _, ok := objs[best][playerIface]["Track"]; !ok {
			c.st.SetTrack(player.Track{})
		}
		c.apply(objs[best][playerIface])
	}
}

// setPlayer switches to the player at path ("" for none) and records the
// MediaControl1 fallback. It reports whether the player changed.
func (c *Client) setPlayer(conn *dbus.Conn, path, control dbus.ObjectPath) bool {
	c.mu.Lock()
	changed := c.current != path
	c.conn, c.current, c.control = conn, path, control
	c.mu.Unlock()
	if changed {
		if path == "" {
			c.st.Logf("bluez", "no media player")
		} else {
			c.st.Logf("bluez", "following player %s", path)
		}
	}
	c.st.SetPlayerConnected(path != "")
	return changed
}

// apply copies MediaPlayer1 properties into the state. Values of the wrong
// type are logged and skipped.
func (c *Client) apply(props map[string]dbus.Variant) {
	if v, ok := props["Track"]; ok {
		if dict, ok := v.Value().(map[string]dbus.Variant); ok {
			c.setTrack(dict)
		} else {
			c.st.Logf("bluez", "ignoring Track of type %s", v.Signature())
		}
	}
	if v, ok := props["Status"]; ok {
		if s, ok := v.Value().(string); ok {
			c.setStatus(s)
		} else {
			c.st.Logf("bluez", "ignoring Status of type %s", v.Signature())
		}
	}
	if v, ok := props["Position"]; ok {
		if ms, ok := v.Value().(uint32); ok {
			if ms != unknownMs {
				c.st.SetPosition(time.Duration(ms) * time.Millisecond)
			}
		} else {
			c.st.Logf("bluez", "ignoring Position of type %s", v.Signature())
		}
	}
}

func (c *Client) setTrack(dict map[string]dbus.Variant) {
	var t player.Track
	for key, dst := range map[string]*string{"Title": &t.Title, "Artist": &t.Artist, "Album": &t.Album} {
		v, ok := dict[key]
		if !ok {
			continue
		}
		if s, ok := v.Value().(string); ok {
			*dst = s
		} else {
			c.st.Logf("bluez", "ignoring Track.%s of type %s", key, v.Signature())
		}
	}
	u32 := func(key string) (uint32, bool) {
		v, ok := dict[key]
		if !ok {
			return 0, false
		}
		n, ok := v.Value().(uint32)
		if !ok {
			c.st.Logf("bluez", "ignoring Track.%s of type %s", key, v.Signature())
		}
		return n, ok
	}
	if n, ok := u32("Duration"); ok && n != unknownMs {
		t.Duration = time.Duration(n) * time.Millisecond
	}
	if n, ok := u32("TrackNumber"); ok {
		t.Number = n
	}
	if t != c.st.Snapshot().Track {
		c.st.Logf("bluez", "track %q by %q", t.Title, t.Artist)
	}
	c.st.SetTrack(t)
}

func (c *Client) setStatus(s string) {
	var st player.Status
	switch s {
	case "playing", "forward-seek", "reverse-seek":
		st = player.StatusPlaying
	case "paused":
		st = player.StatusPaused
	case "stopped":
		st = player.StatusStopped
	case "error":
		st = player.StatusError
	default:
		c.st.Logf("bluez", "ignoring unknown Status %q", s)
		return
	}
	if st != c.st.Snapshot().Status {
		c.st.Logf("bluez", "status %s", st)
	}
	c.st.SetStatus(st)
}

// Play resumes playback on the phone.
func (c *Client) Play() error { return c.call("Play") }

// Pause pauses playback on the phone.
func (c *Client) Pause() error { return c.call("Pause") }

// Next skips to the next track.
func (c *Client) Next() error { return c.call("Next") }

// Previous goes to the previous track.
func (c *Client) Previous() error { return c.call("Previous") }

// call sends method to the followed MediaPlayer1. Without one it falls back
// to the connected device's MediaControl1, whose methods BlueZ 5.66 still
// provides but marks deprecated (doc/media-api.txt).
func (c *Client) call(method string) error {
	c.mu.Lock()
	conn, path, iface := c.conn, c.current, playerIface
	if path == "" {
		path, iface = c.control, controlIface
	}
	c.mu.Unlock()
	if conn == nil || path == "" {
		return ErrNoPlayer
	}
	ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
	defer cancel()
	return conn.Object(busName, path).CallWithContext(ctx, iface+"."+method, 0).Err
}
