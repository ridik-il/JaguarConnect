#!/usr/bin/python3
"""Stand-in for bluetoothd: one connected phone with an AVRCP media player.

Owns org.bluez on the system bus with the objects internal/bluez/client.go reads through
ObjectManager (Device1, MediaControl1, MediaPlayer1; BlueZ 5.66 doc/media-api.txt), so the
app sees a connected phone. It has no methods: the tests send no commands. Audio is
fake_bluealsa.py's.
"""
import subprocess

import dbus
import dbus.mainloop.glib
import dbus.service
from gi.repository import GLib

PROPS, OM = "org.freedesktop.DBus.Properties", "org.freedesktop.DBus.ObjectManager"
DEVICE = "/org/bluez/hci0/dev_00_00_5E_00_53_01"
PLAYER = DEVICE + "/player0"


class Obj(dbus.service.Object):
    def __init__(self, bus, path, ifaces):
        super().__init__(bus, path)
        self.ifaces = ifaces

    @dbus.service.method(PROPS, "ss", "v")
    def Get(self, iface, prop):
        return self.ifaces[iface][prop]

    @dbus.service.method(PROPS, "s", "a{sv}")
    def GetAll(self, iface):
        return dbus.Dictionary(self.ifaces.get(iface, {}), signature="sv")


class Root(dbus.service.Object):
    def __init__(self, bus, objs):
        super().__init__(bus, "/")
        self.objs = objs

    @dbus.service.method(OM, "", "a{oa{sa{sv}}}")
    def GetManagedObjects(self):
        return {o.__dbus_object_path__: o.ifaces for o in self.objs}


dbus.mainloop.glib.DBusGMainLoop(set_as_default=True)
bus = dbus.SystemBus()
track = dbus.Dictionary({"Title": "Test tone", "Artist": "fake_bluez.py", "Album": "Lifecycle",
                         "Duration": dbus.UInt32(600000)}, signature="sv")
objs = [
    Obj(bus, DEVICE, {
        "org.bluez.Device1": {"Connected": True, "Paired": True, "Trusted": True, "Name": "Test phone"},
        "org.bluez.MediaControl1": {"Connected": True, "Player": dbus.ObjectPath(PLAYER)},
    }),
    Obj(bus, PLAYER, {"org.bluez.MediaPlayer1": {
        "Device": dbus.ObjectPath(DEVICE), "Status": "playing", "Position": dbus.UInt32(0),
        "Track": track, "Name": "Test player",
    }}),
]
root = Root(bus, objs)
name = dbus.service.BusName("org.bluez", bus)  # last: clients see the objects at once
subprocess.run(["systemd-notify", "--ready"], check=True)
GLib.MainLoop().run()
