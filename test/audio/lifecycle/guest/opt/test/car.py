#!/usr/bin/python3
"""The car's side of the emulated USB link: car.py stream|idle|unplug|plug."""
import fcntl
import os
import pathlib
import signal
import struct
import sys
import time

USBDEVFS_SETINTERFACE = 0x80085504
HOLDER = pathlib.Path("/run/car.pid")
# Cutting the port's power is what the gadget sees when the cable is pulled.
PORT_OFF = pathlib.Path("/sys/bus/usb/devices/usb1/1-0:1.0/usb1-port1/disable")


def ipod() -> pathlib.Path:
    for _ in range(100):
        for p in pathlib.Path("/sys/bus/usb/devices").glob("*/idProduct"):
            if p.read_text().strip() == "1297":
                return p.parent
        time.sleep(0.1)
    sys.exit("the gadget did not enumerate")


def idle() -> None:
    """End the process that streams; the kernel then selects alternate setting 0."""
    if HOLDER.exists():
        pid = int(HOLDER.read_text())
        HOLDER.unlink()
        os.kill(pid, signal.SIGKILL)
        while pathlib.Path(f"/proc/{pid}").exists():
            time.sleep(0.01)


def stream() -> None:
    """Select the streaming setting and leave a process behind that keeps it selected."""
    idle()
    dev = ipod()
    if (dev / "bConfigurationValue").read_text().strip() != "2":
        (dev / "bConfigurationValue").write_text("2")
    bus, num = (int((dev / n).read_text()) for n in ("busnum", "devnum"))
    fd = os.open(f"/dev/bus/usb/{bus:03}/{num:03}", os.O_RDWR)
    fcntl.ioctl(fd, USBDEVFS_SETINTERFACE, struct.pack("II", 1, 1))
    if pid := os.fork():
        HOLDER.write_text(str(pid))
        os._exit(0)
    signal.pause()


match sys.argv[1]:
    case "stream":
        stream()
    case "idle":
        idle()
    case "unplug":
        PORT_OFF.write_text("1")
    case "plug":
        PORT_OFF.write_text("0")
