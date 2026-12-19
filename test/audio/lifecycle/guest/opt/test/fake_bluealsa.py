#!/usr/bin/python3
"""Stand-in for bluealsa 4.0.0: the D-Bus and FIFO side of one or two A2DP sink PCMs.

A phone "decodes" a 440/1000 Hz tone in real time. As in src/io.c, writes block while the
FIFO is full, a closed FIFO releases the PCM, and audio is discarded while no client has
the PCM open. Control (root): busctl call org.bluealsa /test test.Phone
Connect su NAME RATE | Disconnect s NAME | Play sb NAME ON.
"""
import array
import math
import os
import select
import signal
import socket
import threading
import time

import dbus
import dbus.mainloop.glib
import dbus.service
from gi.repository import GLib

PCM = "org.bluealsa.PCM1"
OM = "org.freedesktop.DBus.ObjectManager"


class Pcm(dbus.service.Object):
    def __init__(self, bus, number, rate):
        self.device = f"/org/bluez/hci0/dev_00_00_00_00_00_{number:02X}"
        self.path = f"/org/bluealsa/hci0/{self.device.rsplit('/', 1)[1]}/a2dpsnk/source"
        super().__init__(bus, self.path)
        self.rate, self.fd, self.ctrl = rate, None, None
        self.playing, self.gone = True, False
        self.lock = threading.Lock()
        frames = rate // 10  # both tones are whole cycles in 100 ms
        tone = array.array("h")
        for n in range(frames):
            tone.extend(int(16000 * math.sin(2 * math.pi * f * n / rate)) for f in (440, 1000))
        self.tone = tone.tobytes()
        threading.Thread(target=self.run, daemon=True).start()

    def props(self):
        return {
            PCM: dbus.Dictionary(
                {
                    "Device": dbus.ObjectPath(self.device),
                    "Sequence": dbus.UInt32(0),
                    "Transport": "A2DP-sink",
                    "Mode": "source",
                    "Format": dbus.UInt16(0x8210),
                    "Channels": dbus.Byte(2),
                    "Sampling": dbus.UInt32(self.rate),
                    "Codec": "SBC",
                    "Delay": dbus.UInt16(0),
                    "SoftVolume": True,
                    "Volume": dbus.UInt16(0x7F7F),
                },
                signature="sv",
            )
        }

    @dbus.service.method(PCM, out_signature="hh")
    def Open(self):
        with self.lock:
            if self.fd is not None:
                raise dbus.DBusException("Device or resource busy", name="org.freedesktop.DBus.Error.Failed")
            r, self.fd = os.pipe()
            os.set_blocking(self.fd, False)
            self.ctrl, peer = socket.socketpair(socket.AF_UNIX, socket.SOCK_SEQPACKET)
        print("PCM opened", flush=True)
        fds = dbus.types.UnixFd(r), dbus.types.UnixFd(peer)
        os.close(r)
        peer.close()
        return fds

    def release(self):
        with self.lock:
            if self.fd is not None:
                os.close(self.fd)
                self.ctrl.close()
                self.fd = None
                print("PCM closed", flush=True)

    def run(self):
        chunk = len(self.tone) // 10  # 10 ms
        pos, due = 0, time.monotonic()
        while not self.gone:
            due += 0.01
            time.sleep(max(0.0, due - time.monotonic()))
            if not self.playing or self.fd is None:
                continue
            data = self.tone[pos : pos + chunk]
            pos = (pos + chunk) % len(self.tone)
            while data and not self.gone:
                try:
                    data = data[os.write(self.fd, data) :]
                except BlockingIOError:
                    poll = select.poll()
                    poll.register(self.fd, select.POLLOUT)
                    poll.poll(200)
                    due = time.monotonic()  # the backlog is lost, the latency stays
                except BrokenPipeError:
                    self.release()
                    break
        self.release()


class Manager(dbus.service.Object):
    def __init__(self, bus):
        super().__init__(bus, "/org/bluealsa")
        self.bus, self.pcms = bus, {}

    @dbus.service.method(OM, out_signature="a{oa{sa{sv}}}")
    def GetManagedObjects(self):
        return dbus.Dictionary({p.path: p.props() for p in self.pcms.values()}, signature="oa{sa{sv}}")

    @dbus.service.signal(OM, signature="oa{sa{sv}}")
    def InterfacesAdded(self, path, ifaces):
        pass

    @dbus.service.signal(OM, signature="oas")
    def InterfacesRemoved(self, path, ifaces):
        pass


class Phone(dbus.service.Object):
    def __init__(self, bus, manager):
        super().__init__(bus, "/test")
        self.bus, self.m = bus, manager

    @dbus.service.method("test.Phone", in_signature="su")
    def Connect(self, name, rate):
        pcm = self.m.pcms[name] = Pcm(self.bus, {"a": 1}.get(name, 2), int(rate))
        self.m.InterfacesAdded(dbus.ObjectPath(pcm.path), pcm.props())

    @dbus.service.method("test.Phone", in_signature="s")
    def Disconnect(self, name):
        pcm = self.m.pcms.pop(name, None)
        if pcm:
            pcm.gone = True
            pcm.remove_from_connection()
            self.m.InterfacesRemoved(dbus.ObjectPath(pcm.path), [PCM])

    @dbus.service.method("test.Phone", in_signature="sb")
    def Play(self, name, on):
        self.m.pcms[name].playing = bool(on)


signal.signal(signal.SIGPIPE, signal.SIG_IGN)
dbus.mainloop.glib.DBusGMainLoop(set_as_default=True)
system_bus = dbus.SystemBus()
manager = Manager(system_bus)
phone = Phone(system_bus, manager)
name = dbus.service.BusName("org.bluealsa", system_bus)
GLib.MainLoop().run()
