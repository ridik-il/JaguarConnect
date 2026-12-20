"""Minimal org.bluez on the bus in DBUS_SYSTEM_BUS_ADDRESS, for bluetooth-real.sh.

One adapter, its devices and the agent manager: enough for the real bluetoothctl.
Usage: fakebluez.py STATE_DIR
  STATE_DIR/devices  initial devices, "MAC|name|paired|trusted[|connected[|input]]" per line;
                     "input" is a keyboard, all others offer A2DP audio
  STATE_DIR/cmd      fifo with commands:
      pair MAC NAME   a phone pairs (refused as in BlueZ: not pairable, no agent, bond exists)
      keep MAC        from now on this device does not disconnect
      auth MAC        ask the agent to authorize A2DP, as BlueZ does for an untrusted device
  STATE_DIR/events   log of everything that changed
"""

import os
import sys

import dbus
import dbus.mainloop.glib
import dbus.service
from gi.repository import GLib

dbus.mainloop.glib.DBusGMainLoop(set_as_default=True)
d = sys.argv[1]
bus = dbus.SystemBus()
name = dbus.service.BusName("org.bluez", bus)
PROPS, OM = "org.freedesktop.DBus.Properties", "org.freedesktop.DBus.ObjectManager"
objs, agent, keep = {}, {}, set()


def ev(s):
    with open(d + "/events", "a") as f:
        f.write(s + "\n")


class Obj(dbus.service.Object):
    def __init__(self, path, ifs):
        super().__init__(bus, path)
        self.path, self.ifs = path, ifs
        objs[path] = self

    @dbus.service.method(PROPS, "ss", "v")
    def Get(self, i, p):
        return self.ifs[i][p]

    @dbus.service.method(PROPS, "s", "a{sv}")
    def GetAll(self, i):
        return self.ifs[i]

    @dbus.service.method(PROPS, "ssv")
    def Set(self, i, p, v):
        self.put(i, p, v)
        ev(f"{p}={v}")

    def put(self, i, p, v):
        self.ifs[i][p] = v
        self.PropertiesChanged(i, {p: v}, [])

    @dbus.service.signal(PROPS, "sa{sv}as")
    def PropertiesChanged(self, i, c, inv):
        pass


class Root(dbus.service.Object):
    @dbus.service.method(OM, "", "a{oa{sa{sv}}}")
    def GetManagedObjects(self):
        return {o.path: o.ifs for o in objs.values()}

    @dbus.service.signal(OM, "oa{sa{sv}}")
    def InterfacesAdded(self, p, i):
        pass

    @dbus.service.signal(OM, "oas")
    def InterfacesRemoved(self, p, i):
        pass


class Mgr(Obj):
    @dbus.service.method("org.bluez.AgentManager1", "os", sender_keyword="s")
    def RegisterAgent(self, p, cap, s=None):
        agent.update(s=s, p=p)
        ev("agent " + cap)
        bus.watch_name_owner(s, lambda o: o or (agent.clear(), ev("agent gone")))

    @dbus.service.method("org.bluez.AgentManager1", "o")
    def UnregisterAgent(self, p):
        agent.clear()
        ev("agent gone")


class Adapter(Obj):
    @dbus.service.method("org.bluez.Adapter1", "o")
    def RemoveDevice(self, p):
        o = objs.pop(p)
        o.remove_from_connection()
        root.InterfacesRemoved(p, ["org.bluez.Device1"])
        ev("removed " + o.ifs[D]["Address"])


class Device(Obj):
    @dbus.service.method("org.bluez.Device1")
    def Connect(self):
        self.put(D, "Connected", True)
        ev("connect " + self.ifs[D]["Address"])

    @dbus.service.method("org.bluez.Device1")
    def Disconnect(self):
        if self.ifs[D]["Address"] in keep:
            raise dbus.exceptions.DBusException("kept", name="org.bluez.Error.Failed")
        self.put(D, "Connected", False)
        ev("disconnect " + self.ifs[D]["Address"])


SOURCE, INPUT = (f"0000{u}-0000-1000-8000-00805f9b34fb" for u in ("110a", "1124"))
D, A = "org.bluez.Device1", "org.bluez.Adapter1"
root = Root(bus, "/")
Mgr("/org/bluez", {"org.bluez.AgentManager1": {}})
ad = Adapter(
    "/org/bluez/hci0",
    {
        A: {
            "Address": "00:00:00:00:00:00",
            "AddressType": "public",
            "Name": "jaguarconnect",
            "Alias": "jaguarconnect",
            "Powered": True,
            "Discoverable": False,
            "DiscoverableTimeout": dbus.UInt32(180),
            "Pairable": False,
            "PairableTimeout": dbus.UInt32(180),
            "Discovering": False,
            "UUIDs": dbus.Array([], "s"),
        }
    },
)


def path(m):
    return "/org/bluez/hci0/dev_" + m.replace(":", "_")


def add(m, n, paired, trusted=False, connected=False, uuid=SOURCE):
    o = Device(
        path(m),
        {
            D: {
                "Address": m,
                "AddressType": "public",
                "Name": n,
                "Alias": n,
                "Paired": paired,
                "Bonded": paired,
                "Trusted": trusted,
                "Blocked": False,
                "Connected": connected,
                "LegacyPairing": False,
                "UUIDs": dbus.Array([uuid], "s"),
                "Adapter": dbus.ObjectPath("/org/bluez/hci0"),
            }
        },
    )
    root.InterfacesAdded(o.path, o.ifs)
    return o


for line in open(d + "/devices"):
    m, n, p, t, c, kind = (line.rstrip("\n").split("|") + ["", ""])[:6]
    add(m, n, p == "1", t == "1", c == "1", INPUT if kind == "input" else SOURCE)


def cmd(src, cond):
    for line in os.read(fd, 4096).decode().splitlines():
        a = line.split(" ", 2)
        if a[0] == "pair":
            ok = ad.ifs[A]["Pairable"] and agent and path(a[1]) not in objs
            ev(f"pair {a[1]} {'ok' if ok else 'refused'}")
            if ok:
                o = add(a[1], a[2], False)
                o.put(D, "Connected", True)
                GLib.timeout_add(200, lambda: o.put(D, "Paired", True))
        elif a[0] == "keep":
            keep.add(a[1])
            ev("keep " + a[1])
        elif a[0] == "auth" and agent:
            bus.call_async(
                agent["s"],
                agent["p"],
                "org.bluez.Agent1",
                "AuthorizeService",
                "os",
                (path(a[1]), "0000110d-0000-1000-8000-00805f9b34fb"),
                lambda *r: ev("auth ok"),
                lambda e: ev("auth " + e.get_dbus_name()),
            )
    return True


os.mkfifo(d + "/cmd")
fd = os.open(d + "/cmd", os.O_RDWR | os.O_NONBLOCK)
GLib.io_add_watch(fd, GLib.IO_IN, cmd)
ev("ready")
GLib.MainLoop().run()
