#!/usr/bin/python3
"""The car's side of the emulated USB link.

car.py stream|idle|unplug|plug      one action; "stream" selects the stream without asking
car.py drive [--no-auth] [--withhold-rates]
    Runs until killed. For every USB connection it speaks iAP over hidraw as the accessory
    and selects the streaming interface only once the iPod has agreed a sample rate. It offers
    its sample rates unasked, as the 2014 Jaguar XF did: just before it signs, or right after
    identification when it does not authenticate.

The iAP code here shares nothing with the app or its library. Formats and order come from
docs/research/authentication.md and the Jaguar's traces.
"""
import argparse
import fcntl
import os
import pathlib
import select
import signal
import struct
import sys
import time

USBDEVFS_SETINTERFACE = 0x80085504
HOLDER = pathlib.Path("/run/car.pid")
# Cutting the port's power is what the gadget sees when the cable is pulled.
PORT_OFF = pathlib.Path("/sys/bus/usb/devices/usb1/1-0:1.0/usb1-port1/disable")

LIMIT = 20  # seconds the car waits for the negotiation
RATES = (32000, 44100, 48000)
LINGOES = 1 << 0x00 | 1 << 0x02 | 1 << 0x04 | 1 << 0x0A
# Output reports of the gadget's HID descriptor: ID and data bytes after the link control byte.
OUT_REPORTS = ((5, 7), (6, 9), (7, 13), (8, 19), (9, 62))
FILLER = bytes(range(1, 101))  # sent as certificate and signature; the app does not check them


def find_ipod() -> pathlib.Path | None:
    for p in pathlib.Path("/sys/bus/usb/devices").glob("*/idProduct"):
        try:
            if p.read_text().strip() == "1297":
                return p.parent
        except OSError:  # unplugged meanwhile
            pass
    return None


def ipod() -> pathlib.Path:
    for _ in range(100):
        if dev := find_ipod():
            return dev
        time.sleep(0.1)
    sys.exit("the gadget did not enumerate")


def select_config(dev: pathlib.Path) -> None:
    if (dev / "bConfigurationValue").read_text().strip() != "2":
        (dev / "bConfigurationValue").write_text("2")


def select_stream(dev: pathlib.Path) -> int:
    """Select the streaming setting. It stays selected while the returned file is open."""
    bus, num = (int((dev / n).read_text()) for n in ("busnum", "devnum"))
    fd = os.open(f"/dev/bus/usb/{bus:03}/{num:03}", os.O_RDWR)
    fcntl.ioctl(fd, USBDEVFS_SETINTERFACE, struct.pack("II", 1, 1))
    return fd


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
    select_config(dev)
    select_stream(dev)
    if pid := os.fork():
        HOLDER.write_text(str(pid))
        os._exit(0)
    signal.pause()


class Session:
    """One USB connection: the accessory's half of the iAP negotiation."""

    def __init__(self, hidraw: str, no_auth: bool, withhold_rates: bool):
        self.fd = os.open(hidraw, os.O_RDWR)
        self.no_auth = no_auth
        self.withhold_rates = withhold_rates
        self.frame = b""
        self.offered = False
        self.rate = 0
        self.missing = ["identification accepted", "certificate accepted", "authentication passed", "sample rate agreed"]
        if no_auth:
            self.missing = ["identification accepted", "sample rate agreed"]
        # Options: 2 = authenticate now, 0 = never. Device ID 0 = no authentication chip.
        self.send(0x00, 0x13, struct.pack(">III", LINGOES, *((0, 0) if no_auth else (2, 0x200))))

    def send(self, lingo: int, cmd: int, data: bytes = b"") -> None:
        print(f"car > {lingo:02X} {cmd:02X} {data[:12].hex(' ')} ({len(data)} bytes)", flush=True)
        body = bytes((lingo, cmd)) + data
        head = bytes((len(body),)) if len(body) < 256 else b"\0" + struct.pack(">H", len(body))
        packet = b"\x55" + head + body + bytes((-sum(head + body) & 0xFF,))
        first = True
        while packet:
            report, size = next((r for r in OUT_REPORTS if r[1] >= len(packet)), OUT_REPORTS[-1])
            part, packet = packet[:size], packet[size:]
            link = (0 if first else 1) | (2 if packet else 0)  # continues | more to follow
            os.write(self.fd, bytes((report, link)) + part.ljust(size, b"\0"))
            first = False

    def step(self, name: str) -> None:
        if name in self.missing:
            self.missing.remove(name)
            print(f"car: {name}", flush=True)

    def receive(self, timeout: float) -> None:
        """Handle one report from the iPod. OSError: the iPod is gone."""
        if not select.select([self.fd], [], [], timeout)[0]:
            return
        report = os.read(self.fd, 256)
        self.frame = (self.frame if report[1] & 1 else b"") + report[2:]
        if report[1] & 2:
            return
        rest = self.frame
        while rest[:1] == b"\x55":
            start, size = (2, rest[1]) if rest[1] else (4, int.from_bytes(rest[2:4], "big"))
            end = start + size
            if sum(rest[1 : end + 1]) & 0xFF or len(rest) <= end:
                sys.exit(f"broken packet from the iPod: {rest.hex(' ')}")
            self.handle(rest[start], rest[start + 1], rest[start + 2 : end])
            rest = rest[end + 1 :]

    def offer_rates(self) -> None:
        if not self.withhold_rates:
            self.send(0x0A, 0x03, struct.pack(f">{len(RATES)}I", *RATES))
            self.offered = True

    def handle(self, lingo: int, cmd: int, data: bytes) -> None:
        print(f"car < {lingo:02X} {cmd:02X} {data.hex(' ')}", flush=True)
        match lingo, cmd:
            case 0x00, 0x02 if data == b"\x00\x13":
                self.step("identification accepted")
                if self.no_auth:
                    self.offer_rates()
            case 0x00, 0x02 if data == b"\x00\x15":
                self.send(0x00, 0x15, b"\x02\x00\x01\x01" + FILLER)  # second and last section
            case 0x00, 0x14:
                self.send(0x00, 0x15, b"\x02\x00\x00\x01" + FILLER)
            case 0x00, 0x16 if data == b"\x00":
                self.step("certificate accepted")
            case 0x00, 0x17 if len(data) == 21:  # challenge and retry counter
                self.offer_rates()
                self.send(0x00, 0x18, FILLER)
            case 0x00, 0x19 if data == b"\x00":
                self.step("authentication passed")
            case 0x0A, 0x02:
                self.offer_rates()
            case 0x0A, 0x04 if len(data) == 12:
                rate = int.from_bytes(data[:4], "big")
                if self.offered and rate in RATES:
                    self.send(0x0A, 0x00, b"\x00\x04")
                    self.rate = rate
                    self.step("sample rate agreed")


def drive(no_auth: bool, withhold_rates: bool) -> None:
    while True:
        try:
            dev = ipod_when_plugged()
            select_config(dev)
            while not (nodes := list(dev.glob("*/*/hidraw/hidraw*"))):
                dev.stat()  # raises when unplugged
                time.sleep(0.05)
            print("car: iPod connected", flush=True)
            session = Session(f"/dev/{nodes[0].name}", no_auth, withhold_rates)
        except OSError as e:
            print(f"car: connection lost early: {e}", flush=True)
            time.sleep(0.1)
            continue
        usb = None
        try:
            deadline = time.monotonic() + LIMIT
            while session.missing and time.monotonic() < deadline:
                session.receive(0.2)
            if session.missing:
                print(f"car: NOT selecting the stream, never got: {', '.join(session.missing)}", flush=True)
            else:
                usb = select_stream(dev)
                print(f"car: SELECTED the stream at {session.rate} Hz", flush=True)
            while True:
                session.receive(60)
        except OSError as e:
            print(f"car: iPod disconnected: {e}", flush=True)
        os.close(session.fd)
        if usb is not None:
            os.close(usb)


def ipod_when_plugged() -> pathlib.Path:
    while not (dev := find_ipod()):
        time.sleep(0.05)
    return dev


parser = argparse.ArgumentParser()
parser.add_argument("action", choices=("stream", "idle", "unplug", "plug", "drive"))
parser.add_argument("--no-auth", action="store_true", help="identify as a car without an authentication chip")
parser.add_argument("--withhold-rates", action="store_true", help="never offer sample rates")
args = parser.parse_args()
match args.action:
    case "stream":
        stream()
    case "idle":
        idle()
    case "unplug":
        PORT_OFF.write_text("1")
    case "plug":
        PORT_OFF.write_text("0")
    case "drive":
        drive(args.no_auth, args.withhold_rates)
