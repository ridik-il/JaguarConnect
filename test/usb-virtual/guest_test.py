"""Bind, failure and cleanup tests for the ipod-gadget modules, run as root in the guest."""
import contextlib
import ctypes
import fcntl
import glob
import os
import re
import select
import signal
import struct
import subprocess
import sys
import time

KVER = os.uname().release
UDC = "/sys/class/udc/dummy_udc.0"
GADGET = ("g_ipod_gadget", "g_ipod_hid", "g_ipod_audio")
BAD = re.compile(r"BUG:|WARNING:|Oops|KASAN|general protection|possible recursive|unreferenced object")
libc = ctypes.CDLL(None, use_errno=True)


def check(name, ok, detail=""):
    print(f"{'PASS' if ok else 'FAIL'} {name}{': ' + str(detail) if detail != '' else ''}", flush=True)
    return ok


def section(title):
    print(f"\n### {title}", flush=True)


def run(*cmd, timeout=60):
    p = subprocess.run(cmd, capture_output=True, text=True, timeout=timeout)
    return p.returncode, (p.stdout + p.stderr).strip()


def read(path):
    try:
        with open(path) as f:
            return f.read().strip()
    except OSError:
        return None


def write(path, value):
    with open(path, "w") as f:
        f.write(value)


def wait_for(cond, timeout):
    end = time.monotonic() + timeout
    while time.monotonic() < end:
        if got := cond():
            return got
        time.sleep(0.1)
    return None


# dmesg: take what is new since the last call, and remember anything that looks like a kernel bug.
kernel_bugs = []


def dmesg():
    out = run("dmesg", "-c")[1]
    kernel_bugs.extend(line for line in out.splitlines() if BAD.search(line))
    return out


def gadget_lines(log):
    return [m for m in re.sub(r"^\[ *[\d.]+\] ", "", log, flags=re.M).splitlines()
            if re.search(r"g_ipod|ipod-gadget|udc|UDC", m) and " = " not in m]


def host_device():
    for d in glob.glob("/sys/bus/usb/devices/*/idVendor"):
        if read(d) == "05ac":
            return os.path.dirname(d)
    return None


def gadget_card():
    """Number of the ALSA card that g_ipod_audio creates (id iPodUSB)."""
    m = re.search(r"^ *(\d+) \[iPodUSB ", read("/proc/asound/cards") or "", re.M)
    return m and m.group(1)


def state():
    return {"function": read(UDC + "/function"), "iap0": os.path.exists("/dev/iap0"),
            "card": bool(gadget_card()),
            "refs": [read(f"/sys/module/{m}/refcnt") for m in GADGET[1:]], "usb": bool(host_device())}


UNBOUND = {"function": "", "iap0": False, "card": False, "refs": ["0", "0"], "usb": False}


def modprobe(*params):
    """Same order as jaguarconnect-gadget.service, with parameters for the last module."""
    rc = run("modprobe", "-a", "libcomposite", "usb_f_mass_storage", "g_ipod_audio", "g_ipod_hid")[0]
    return rc or run("modprobe", "g_ipod_gadget", *params)[0]


def unload():
    return run("modprobe", "-r", *GADGET)


@contextlib.contextmanager
def dummy(**params):
    subprocess.run(["modprobe", "dummy_hcd", *(f"{k}={v}" for k, v in params.items())], check=True)
    dmesg()
    try:
        yield
    finally:
        unload()
        subprocess.run(["modprobe", "-r", "dummy_hcd"], check=True)


@contextlib.contextmanager
def opened_iap0():
    """The gadget connects to the host while /dev/iap0 is open."""
    fd = os.open("/dev/iap0", os.O_RDWR | os.O_NONBLOCK)
    try:
        yield fd, wait_for(host_device, 15)
    finally:
        os.close(fd)


def descriptors(*params):
    """Raw device and configuration descriptors as the host reads them."""
    modprobe(*params)
    with opened_iap0() as (_, dev):
        raw = b""
        if dev:
            with open(dev + "/descriptors", "rb") as f:
                raw = f.read()
    unload()
    return raw.hex()


def select_config(dev, value):
    write(dev + "/bConfigurationValue", str(value))
    return read(dev + "/bConfigurationValue")


def hid_exchange(iap, dev):
    """One report each way between /dev/iap0 and the host's hidraw node."""
    nodes = wait_for(lambda: glob.glob(dev + "/*/*/hidraw/hidraw*"), 15)
    if not check("host creates a hidraw node", bool(nodes)):
        return
    desc = open(os.path.dirname(os.path.dirname(nodes[0])) + "/report_descriptor", "rb").read()
    check("HID report descriptor", len(desc) == 96 and desc[:3] == b"\x06\x00\xff", f"{len(desc)} bytes")
    node = "/dev/" + os.path.basename(nodes[0])
    hid = os.open(node, os.O_RDWR | os.O_NONBLOCK)

    def receive(fd):
        return os.read(fd, 256) if select.select([fd], [], [], 10)[0] else None

    up = bytes([0x01]) + bytes(range(0xA0, 0xAC))       # input report 1: 12 data bytes
    os.write(iap, up)
    got = receive(hid)
    check("HID device to host", got == up, got and got.hex())
    down = bytes([0x05]) + bytes(range(0x10, 0x18))     # output report 5: 8 data bytes
    os.write(hid, down)
    got = receive(iap)
    check("HID host to device", got == down, got and got.hex())
    os.close(hid)


def config_interfaces(dev):
    return [read(i + "/bInterfaceClass") for i in sorted(glob.glob(dev + "/*:*.*"))]


def iso(name):
    return int(read("/sys/module/dummy_hcd/parameters/" + name))


def miss(packets):
    """Fail the next packets with -ENODATA. Returns how many were not even queued after 5 s."""
    write("/sys/module/dummy_hcd/parameters/iso_miss", str(packets))
    wait_for(lambda: iso("iso_miss") == 0, 5)
    return iso("iso_miss")


def audible():
    """Whether the UDC takes at least 50 packets with sound within 10 s."""
    start = iso("iso_signal")
    return bool(wait_for(lambda: iso("iso_signal") - start >= 50 * 176, 10))


def pcm_position():
    status = read(f"/proc/asound/card{gadget_card()}/pcm0p/sub0/status") or ""
    m = re.search(r"^hw_ptr *: (\d+)", status, re.M)
    return int(m[1]) * 4 if m else None     # bytes


class Stream:
    """aplay plays noise while the host has the streaming alternate setting selected."""

    def __init__(self, dev):
        bus, num = (int(read(f"{dev}/{n}")) for n in ("busnum", "devnum"))
        self.fd = os.open(f"/dev/bus/usb/{bus:03}/{num:03}", os.O_RDWR)
        self.player = None

    def alt(self, setting):
        usbdevfs_setinterface = 0x80085504
        fcntl.ioctl(self.fd, usbdevfs_setinterface, struct.pack("II", 1, setting))

    def play(self):
        self.stop_player()
        self.player = subprocess.Popen(
            ["aplay", "-q", "-D", f"hw:{gadget_card()},0", "-t", "raw", "-f", "cd", "/dev/urandom"],
            stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)

    def stop_player(self):
        """Returns what aplay said if it had already ended, else None."""
        ended = None
        if self.player:
            if self.player.poll() is not None:
                ended = self.player.stdout.read().strip()
            self.player.kill()
            self.player.wait()
            self.player = None
        return ended

    def start(self):
        self.alt(1)
        self.play()
        return audible()

    def close(self):
        self.stop_player()
        os.close(self.fd)


def leaks():
    """Objects kmemleak still reports after a second scan; young objects are not reported."""
    time.sleep(6)
    for _ in range(2):
        write("/sys/kernel/debug/kmemleak", "scan")
    return read("/sys/kernel/debug/kmemleak")


def load_failing_nth(nth):
    """Load g_ipod_gadget with the nth kernel allocation of this thread failing.
    Returns (errno, whether an allocation was made to fail)."""
    path = run("modinfo", "-n", "g_ipod_gadget")[1]
    fd = os.open(path, os.O_RDONLY)
    ctl = os.open("/proc/thread-self/fail-nth", os.O_RDWR)
    arg = b"%d" % nth
    finit_module = 313
    os.write(ctl, arg)
    rc = libc.syscall(finit_module, fd, b"", 0)
    err = ctypes.get_errno() if rc else 0
    left = os.pread(ctl, 16, 0).strip(b"\0\n ")
    os.write(ctl, b"0")
    os.close(ctl)
    os.close(fd)
    return err, left == b"0"


def test_missed_packets_unpatched():
    section("missed packets (injected -ENODATA)")
    with dummy(iso_ep=1):
        modprobe()
        with opened_iap0() as (_, dev):
            select_config(dev, 2)
            stream = Stream(dev)
            check("stream starts", stream.start())
            check("still audible after 3 spread-out misses", not any(miss(1) for _ in range(3)) and audible())
            miss(1)
            check("unpatched: silent after the fourth miss", not audible())
            print("aplay:", stream.stop_player())
            stream.play()
            check("unpatched: still silent with a new player", not audible())
            stream.alt(0)
            check("audible again after alternate setting 0 and 1", stream.start())
            print("packets of a burst of 100 that were never queued:", miss(100))
            check("unpatched: silent after a burst", not audible())
            stream.close()
        unload()


def test_missed_packets():
    section("missed packets (injected -ENODATA), switching, disconnect and unload while streaming")
    with dummy(iso_ep=1):
        modprobe()
        with opened_iap0() as (_, dev):
            select_config(dev, 2)
            stream = Stream(dev)
            check("stream starts", stream.start())
            dmesg()
            check("20 spread-out misses", not any(miss(1) for _ in range(20)))
            check("audible afterwards", audible())
            check("burst of 5 misses", miss(5) == 0)
            check("audible afterwards", audible())
            taken, position = iso("iso_bytes"), pcm_position()
            check("burst of 100 misses", miss(100) == 0)
            taken, position = iso("iso_bytes") - taken, (pcm_position() or 0) - (position or 0)
            # A dropped packet counts as played: the pointer is ahead of the bytes the host took.
            ahead = round((position - taken) / 176.4)
            check("pointer moved over the missed packets", abs(ahead - 100) <= 40, f"{ahead} packets more than taken")
            check("audible afterwards", audible())
            check("the same aplay still runs", stream.player.poll() is None)
            miss(2000)
            log = dmesg()
            logged = log.count("missed packet")
            check("2125 misses: log is rate limited", 0 < logged <= 100, f"{logged} lines")
            check("no request was lost", "request lost" not in log)
            check("stream continues after 2000 misses in a row", stream.start())

            ok = True
            for _ in range(20):
                write("/sys/module/dummy_hcd/parameters/iso_miss", "7")
                stream.alt(0)
                stream.alt(1)
            for _ in range(5):
                stream.alt(0)
                ok = stream.start() and ok
            check("alternate setting 1, 0, 1 while streaming: audible each time", ok)
            stream.alt(0)
            check("silent at alternate setting 0", not audible())
            check("stream starts again", stream.start())

            port = glob.glob("/sys/bus/usb/devices/usb*/*/usb*-port1/disable")[0]
            write("/sys/module/dummy_hcd/parameters/iso_miss", "3")
            write(port, "1")
            check("cable pulled while streaming: no device", wait_for(lambda: not host_device(), 10))
            check("cable pulled: silent", not audible())
            stream.close()
            write(port, "0")
            dev = wait_for(host_device, 15)
            if check("plugged in again: enumerates", bool(dev)):
                select_config(dev, 2)
                stream = Stream(dev)
                check("plugged in again: stream starts", stream.start())
        # Closing /dev/iap0 disconnects the gadget while it streams.
        check("iap0 closed while streaming: no device", wait_for(lambda: not host_device(), 10))
        stream.close()
        check("unload", unload()[0] == 0)


def test_unload_while_streaming():
    """Last test: a child keeps /dev/iap0 open until the guest ends, because only an open iap0
    keeps the gadget connected, and closing it after the unload is a known upstream bug."""
    section("unload while streaming")
    subprocess.run(["modprobe", "dummy_hcd", "iso_ep=1"], check=True)
    modprobe()
    if os.fork() == 0:
        os.open("/dev/iap0", os.O_RDWR | os.O_NONBLOCK)
        while True:
            signal.pause()
    dev = wait_for(host_device, 15)
    select_config(dev, 2)
    stream = Stream(dev)
    check("stream starts", stream.start())
    write("/sys/module/dummy_hcd/parameters/iso_miss", "3")
    rc, out = run("modprobe", "-r", "g_ipod_gadget")
    check("g_ipod_gadget unloads while streaming", rc == 0, out)
    s = state()
    check("no gadget, card or device left", not (s["function"] or s["card"] or s["usb"]), s)
    print("aplay:", stream.stop_player())
    stream.close()


def test_unpatched():
    section("descriptors of every working mode")
    with dummy(iso_ep=1):
        for mode in ([], ["disable_audio=1"], ["only_ipod=1"], ["swap_configs=1"]):
            print("DESC", "+".join(mode) or "default", descriptors(*mode))
    test_missed_packets_unpatched()
    section("audio bind fails: no isochronous endpoint")
    with dummy():
        rc = modprobe()
        print("modprobe exit", rc, state())
        with opened_iap0() as (_, dev):
            print("\n".join(gadget_lines(dmesg())))
            print("host sees", dev, "configurations", read(dev + "/bNumConfigurations"))
        unload()
        modprobe()
        unload()
        print("leaks:", leaks() or "none")
        modprobe()
        with opened_iap0() as (_, dev):
            print("selecting configuration 2", flush=True)
            select_config(dev, 2)
            time.sleep(5)
            print("survived:", state(), "\n".join(dmesg().splitlines()[-40:]))


def test_patched():
    section("descriptors of every working mode")
    with dummy(iso_ep=1):
        for mode in ([], ["disable_audio=1"], ["only_ipod=1"], ["swap_configs=1"]):
            print("DESC", "+".join(mode) or "default", descriptors(*mode))

    section("(a) audio bind fails: no isochronous endpoint")
    with dummy():
        for mode in ([], ["only_ipod=1"]):
            name = " ".join(mode) or "default"
            rc = modprobe(*mode)
            s = state()
            log = dmesg()
            print("\n".join(gadget_lines(log)))
            print("modprobe exit", rc, s)
            check(f"{name}: nothing bound", s == UNBOUND, s)
            check(f"{name}: failure logged", "cannot add function ipod_audio: -19" in log)
            check(f"{name}: no USB device", wait_for(host_device, 3) is None)
            check(f"{name}: unload", unload()[0] == 0)
        ok = all(modprobe() == 0 and state() == UNBOUND and unload()[0] == 0 for _ in range(10))
        check("10 more loads and unloads", ok)
        check("binds in the same UDC afterwards", modprobe("disable_audio=1") == 0 and state()["function"] == "g_ipod")

    section("(b) disable_audio=1")
    with dummy():
        for mode, configs in (["disable_audio=1"], "2"), (["disable_audio=1", "only_ipod=1"], "1"):
            name = " ".join(mode)
            modprobe(*mode)
            print(state())
            with opened_iap0() as (iap, dev):
                if check(f"{name}: enumerates", bool(dev)):
                    check(f"{name}: configurations", read(dev + "/bNumConfigurations") == configs, configs)
                    check(f"{name}: configuration 2 selected", select_config(dev, 2) == "2")
                    check(f"{name}: interfaces", config_interfaces(dev) == ["03"], config_interfaces(dev))
                    hid_exchange(iap, dev)
            check(f"{name}: host sees disconnect on close", wait_for(lambda: not host_device(), 10))
            check(f"{name}: unload", unload()[0] == 0)

    section("(c) all functions bound")
    with dummy(iso_ep=1):
        for mode, configs in ([], "2"), (["only_ipod=1"], "1"):
            name = " ".join(mode) or "default"
            modprobe(*mode)
            s = state()
            check(f"{name}: bound with card and iap0", s["function"] == "g_ipod" and s["card"] and s["iap0"], s)
            with opened_iap0() as (iap, dev):
                if check(f"{name}: enumerates", bool(dev)):
                    check(f"{name}: configurations", read(dev + "/bNumConfigurations") == configs, configs)
                    check(f"{name}: configuration 2 selected", select_config(dev, 2) == "2")
                    check(f"{name}: interfaces", config_interfaces(dev) == ["01", "01", "03"], config_interfaces(dev))
                    hid_exchange(iap, dev)
                    if not mode:
                        print(run("lsusb", "-v", "-d", "05ac:1297")[1])
                        pcm_stall()
            check(f"{name}: unload", unload()[0] == 0)
        check("10 more loads and unloads",
              all(modprobe() == 0 and state()["function"] == "g_ipod" and unload()[0] == 0 for _ in range(10)))

    test_missed_packets()

    section("(d) HID bind fails after audio was bound: no other IN endpoint")
    with dummy(iso_ep=1, iso_in_only=1):
        rc = modprobe("only_ipod=1")
        s, log = state(), dmesg()
        print("\n".join(gadget_lines(log)))
        print("modprobe exit", rc, s)
        check("nothing bound", s == UNBOUND, s)
        check("failure logged", "cannot add function ipod_hid: -19" in log)
        check("unload", unload()[0] == 0)
        modprobe()
        s, log = state(), dmesg()
        print("\n".join(gadget_lines(log)))
        check("mass storage bind fails: nothing bound", s == UNBOUND, s)
        check("mass storage failure logged", "cannot add config 'PTP'" in log)
        check("unload", unload()[0] == 0)

    section("(d) every allocation made while loading g_ipod_gadget fails in turn")
    for inject in ("failslab", "fail_page_alloc"):
        write(f"/sys/kernel/debug/{inject}/ignore-gfp-wait", "N")
        write(f"/sys/kernel/debug/{inject}/verbose", "0")
    write("/sys/kernel/debug/fail_page_alloc/min-order", "0")
    with dummy(iso_ep=1):
        run("modprobe", "-a", "usb_f_mass_storage", "g_ipod_audio", "g_ipod_hid")
        failed_at, bound, load_errors, odd, injected = {}, 0, 0, [], True
        nth = 0
        while injected and nth < 3000:
            nth += 1
            err, injected = load_failing_nth(nth)
            s = state()
            log = dmesg()
            if s["function"]:
                bound += 1
                if not (s["card"] and s["iap0"]):
                    odd.append((nth, s))
            elif err:
                load_errors += 1
            else:
                what = re.findall(r"cannot (?:add|get).*", log)
                failed_at.setdefault(what[0] if what else "no message", []).append(nth)
            if not err:
                rc, out = run("modprobe", "-r", "g_ipod_gadget")
                if rc:
                    odd.append((nth, "unload", out))
            if state() != UNBOUND:
                odd.append((nth, "left behind", state()))
                break
        print(f"{nth} loads: {bound} bound, {load_errors} refused by the module loader")
        for what, where in failed_at.items():
            print(f"  {len(where):4} x {what}  (n={where[0]}..{where[-1]})")
        check("sweep reached the end", not injected)
        check("every load bound completely or not at all", not odd, odd or "")

        hid = [n for what, where in failed_at.items() if "ipod_hid" in what and "add" in what for n in where]
        if check("sweep made the HID bind fail", bool(hid)):
            load_failing_nth(hid[-1])
            check("HID bind failed again", state()["function"] == "")
            run("modprobe", "-r", "g_ipod_gadget")
            run("modprobe", "g_zero")
            check("another gadget connects after a failed HID bind",
                  wait_for(lambda: read(UDC + "/state") == "configured", 15), read(UDC + "/state"))
            run("modprobe", "-r", "g_zero")

    test_unload_while_streaming()

    section("kernel checks")
    dmesg()
    check("no BUG, WARNING, KASAN or lockdep report", not kernel_bugs, kernel_bugs[:20] or "")
    left = leaks()
    check("kmemleak reports nothing", not left, left or "")


def pcm_stall():
    """Play to the gadget's card while the host does not stream from it."""
    number = gadget_card()
    print(read("/proc/asound/cards"))
    start = time.monotonic()
    p = subprocess.Popen(["aplay", "-q", "-D", f"hw:{number},0", "-f", "cd", "/dev/zero"],
                         stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)
    wait_for(lambda: "RUNNING" in (read(f"/proc/asound/card{number}/pcm0p/sub0/status") or ""), 10)
    print("PCM status:", (read(f"/proc/asound/card{number}/pcm0p/sub0/status") or "").replace("\n", "; "))
    print("PCM hw_params:", (read(f"/proc/asound/card{number}/pcm0p/sub0/hw_params") or "").replace("\n", "; "))
    try:
        out = p.communicate(timeout=20)[0].strip()
    except subprocess.TimeoutExpired:
        p.kill()
        out = "still blocked after 20 s"
    print(f"aplay with no host stream: exit {p.returncode} after {time.monotonic() - start:.1f} s: {out}")


if __name__ == "__main__":
    write("/proc/sys/kernel/printk", "1")   # keep the console for this script; panics still print
    print("kernel", KVER, "variant", sys.argv[1])
    write("/sys/kernel/debug/kmemleak", "clear")
    {"unpatched": test_unpatched, "patched": test_patched}[sys.argv[1]]()
    print("\nEND", flush=True)
