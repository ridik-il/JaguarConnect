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
AUDIO = "/sys/module/g_ipod_audio/parameters/"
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
kernel_log = ""


def dmesg():
    global kernel_log
    out = run("dmesg", "-c")[1]
    kernel_log += out + "\n"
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
        self.dev = dev
        self.player = None

    def alt(self, setting):
        usbdevfs_setinterface = 0x80085504
        fcntl.ioctl(self.fd, usbdevfs_setinterface, struct.pack("II", 1, setting))

    def set_sample_rate(self, hz):
        """SET_CUR sampling frequency to the isochronous endpoint, as the car sends it."""
        ep = next(int(os.path.basename(os.path.dirname(t))[3:], 16)
                  for t in glob.glob(self.dev + "/*/ep_*/type") if read(t) == "Isoc")
        data = ctypes.create_string_buffer(hz.to_bytes(3, "little"), 3)
        usbdevfs_control = 0xC0185500
        fcntl.ioctl(self.fd, usbdevfs_control,
                    struct.pack("<BBHHHI4xQ", 0x22, 0x01, 0x0100, ep, 3, 1000, ctypes.addressof(data)))

    def get_sample_rate(self):
        ep = next(int(os.path.basename(os.path.dirname(t))[3:], 16)
                  for t in glob.glob(self.dev + "/*/ep_*/type") if read(t) == "Isoc")
        data = ctypes.create_string_buffer(3)
        usbdevfs_control = 0xC0185500
        fcntl.ioctl(self.fd, usbdevfs_control,
                    struct.pack("<BBHHHI4xQ", 0xA2, 0x81, 0x0100, ep, 3, 1000, ctypes.addressof(data)))
        return int.from_bytes(data.raw, "little")

    def refused(self, setting):
        """Whether the gadget stalls the request for this alternate setting."""
        try:
            self.alt(setting)
        except BrokenPipeError:
            return True
        return False

    def play(self, *options):
        self.stop_player()
        self.player = subprocess.Popen(
            ["aplay", "-q", "-D", f"hw:{gadget_card()},0", "-t", "raw", "-f", "cd", *options, "/dev/urandom"],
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


def hook(**values):
    """Set parameters of ipod_audio-hooks.h."""
    for name, value in values.items():
        write(AUDIO + name, str(value))


def udc_delay(ms):
    """With a delay, completions on CPU 1 run in parallel with everything on CPU 0."""
    write("/sys/module/dummy_hcd/parameters/iso_delay", str(ms))


@contextlib.contextmanager
def streaming():
    """The gadget, connected, with its configuration 2 and a Stream."""
    with dummy(iso_ep=1):
        modprobe()
        with opened_iap0() as (_, dev):
            select_config(dev, 2)
            stream = Stream(dev)
            try:
                yield stream
            finally:
                stream.close()


def test_start():
    section("start of the stream fails (injected)")
    with streaming() as stream:
        for fault in ({"fail_config": 1}, {"fail_enable": 1}, {"fail_queue": 1}, {"fail_queue": 3}):
            name = "injected " + " ".join(f"{k}={v}" for k, v in fault.items())
            stream.alt(0)
            hook(**fault)
            check(f"{name}: alternate setting 1 refused", stream.refused(1))
            check(f"{name}: the next alternate setting 1 plays", stream.start())
        stream.alt(0)
        hook(fail_alloc=1)
        stream.refused(1)
        check("injected fail_alloc=1: alternate setting 1 plays", stream.start())
        hook(fail_alloc=0)
    with dummy(iso_ep=1):
        run("modprobe", "g_ipod_audio")
        for n in range(1, 5):
            hook(fail_alloc=n)
            modprobe()
            check(f"injected fail_alloc={n} while binding: nothing bound", state()["function"] == "", state())
            run("modprobe", "-r", "g_ipod_gadget")
        modprobe()
        check("binds afterwards", state()["function"] == "g_ipod" and state()["card"])


def test_queue():
    section("queueing fails while streaming (injected)")
    with streaming() as stream:
        check("stream starts", stream.start())
        for _ in range(4):
            hook(fail_queue=1)
            wait_for(lambda: read(AUDIO + "fail_queue") == "0", 5)
        check("plays again by itself after four failures: the watchdog restarts the endpoint", audible())
        check("alternate setting 1 again: plays", stream.start())


def test_switch():
    section("alternate setting 0 and 1 while a completion runs on the other CPU (delays injected)")
    with streaming() as stream:
        check("stream starts", stream.start())
        for delays in ((5, 0), (1, 5)):
            udc_delay(delays[0])
            hook(delay_queue=delays[1])
            refused = 0
            for _ in range(50):
                stream.alt(0)
                refused += stream.refused(1)
            check(f"50 times with completion and queue delays of {delays} ms: never refused", not refused, refused)
        udc_delay(0)
        hook(delay_queue=0)
        log = dmesg()
        check("no request lost or queued twice", "request lost" not in log and "cannot queue" not in log)
        check("plays afterwards", stream.start())


def test_pcm():
    section("player killed while a completion copies its data (delay injected)")
    with streaming() as stream:
        stream.alt(1)
        udc_delay(1)
        hook(delay_copy=5)
        status = f"/proc/asound/card{gadget_card()}/pcm0p/sub0/status"
        started = 0
        for _ in range(30):
            stream.play("--period-size=44", "--buffer-size=704")
            started += bool(wait_for(lambda: "RUNNING" in (read(status) or ""), 10))
            stream.stop_player()
        check("30 players started", started == 30, started)
        hook(delay_copy=0)
        udc_delay(0)
        check("plays afterwards", stream.start())


def test_app():
    section("/dev/iap0 closed while a completion runs on the other CPU (delay injected)")
    with dummy(iso_ep=1):
        modprobe()
        for n in range(6):
            with opened_iap0() as (_, dev):
                select_config(dev, 2)
                stream = Stream(dev)
                check("plays", stream.start())
                udc_delay(5)
                time.sleep(0.05)
            check("no device", wait_for(lambda: not host_device(), 10))
            udc_delay(0)
            stream.close()


def test_unplug():
    section("disconnect while a completion runs on the other CPU (delay injected)")
    with dummy(iso_ep=1):
        modprobe()
        port = glob.glob("/sys/bus/usb/devices/usb*/*/usb*-port1/disable")[0]
        with opened_iap0() as (_, dev):
            for n in range(6):
                select_config(dev, 2)
                stream = Stream(dev)
                check("plays", stream.start())
                udc_delay(5)
                time.sleep(0.05)
                write(port, "1")
                check("no device", wait_for(lambda: not host_device(), 10))
                udc_delay(0)
                stream.close()
                write(port, "0")
                dev = wait_for(host_device, 15)


def restarts():
    return int(read(AUDIO + "restarts") or -1)


def udc(name, value):
    write("/sys/module/dummy_hcd/parameters/" + name, str(value))


def test_watchdog():
    section("the endpoint stalls while streaming, the host stops polling (injected)")
    with streaming() as stream:
        udc("iso_pause", 1)
        stream.alt(1)
        stream.play()
        before = restarts(), read(AUDIO + "packets_sent")
        time.sleep(0.5)
        check("host never polls: no restart, no packet", (restarts(), read(AUDIO + "packets_sent")) == before)
        udc("iso_pause", 0)
        check("host polls: plays", audible())
        check("no restart", restarts() == before[0], restarts() - before[0])

        n = restarts()
        udc("iso_stall", 1)
        check("stalled endpoint: plays again by itself", audible())
        check("one restart cleared the stall", restarts() - n == 1 and read(
            "/sys/module/dummy_hcd/parameters/iso_stall") == "N", restarts() - n)

        n = restarts()
        udc("iso_pause", 1)
        wait_for(lambda: restarts() > n, 5)
        time.sleep(0.5)
        check("host stops polling for 0.5 s: one restart", restarts() - n == 1, restarts() - n)
        udc("iso_pause", 0)
        check("host polls again: plays", audible())

        n = restarts()
        dmesg()
        hook(fail_enable=1)
        udc("iso_stall", 1)
        check("the restart fails once: plays again by itself", audible())
        check("failed restart logged", "cannot restart the audio endpoint" in dmesg())
        check("one stall counted", restarts() - n == 1, restarts() - n)

        stream.alt(0)
        n = restarts()
        time.sleep(0.5)
        check("alternate setting 0: no restart", restarts() == n, restarts() - n)


def test_idle():
    section("the host selects the stream and sends no IN token for seconds (injected)")
    with streaming() as stream:
        udc("iso_pause", 1)
        n = restarts()
        stream.alt(1)
        stream.play()
        dmesg()
        time.sleep(0.6)
        check("no restart in the first second", restarts() == n, restarts() - n)
        for _ in range(5):
            stream.set_sample_rate(44100)
            time.sleep(0.5)
        check("sample rate set every 0.5 s: no restart", restarts() == n, restarts() - n)
        time.sleep(5)
        k = restarts() - n
        check("no packet for 5 s more: restarted about every 1.5 s", 2 <= k <= 5, k)
        log = dmesg()
        check("sample rate logged once for 5 equal requests", log.count("sample rate 44100 Hz set by the host") == 1,
              log.count("sample rate 44100 Hz set by the host"))
        check("only the first of these restarts logged", log.count("no audio packet since the start") == 1
              and "completed for 40 ms" not in log, log.count("no audio packet since the start"))
        udc("iso_pause", 0)
        stream.play()   # after 8 s without a period, ALSA has ended the write with -EIO
        check("the host polls: plays", audible())
        check("first packet logged", "first packet after" in dmesg())
        n = restarts()
        time.sleep(2)
        check("playing: no more restarts", restarts() == n, restarts() - n)


def test_rate_and_silence():
    section("sample rate requests, and packets while no player runs")
    with streaming() as stream:
        stream.alt(1)
        check("GET_CUR sampling frequency: 44100 at first", stream.get_sample_rate() == 44100, stream.get_sample_rate())
        stream.set_sample_rate(48000)
        check("GET_CUR after SET_CUR 48000: still 44100", stream.get_sample_rate() == 44100, stream.get_sample_rate())
        stream.set_sample_rate(44100)
        check("a changed rate is logged", "sample rate 48000 Hz set by the host" in dmesg())
        check("player stays running", stream.start())
        stream.alt(0)
        stream.stop_player()
        signal = iso("iso_signal")
        stream.alt(1)
        time.sleep(0.5)
        check("alternate setting 1 again without a player: no audio from before", iso("iso_signal") == signal,
              iso("iso_signal") - signal)
        time.sleep(0.5)
        packets, size, signal = iso("iso_packets"), iso("iso_bytes"), iso("iso_signal")
        time.sleep(2)
        packets, size = iso("iso_packets") - packets, iso("iso_bytes") - size
        # The two counters are read one after the other: allow two packets of skew. 180-byte packets
        # would be 3.6 bytes per packet over.
        check("no player: 44.1 kHz packet sizes (1764 bytes per 10 packets)",
              packets > 500 and abs(size - packets * 176.4) <= 2 * 180, f"{size} bytes in {packets} packets")
        check("no player: the packets are silent", iso("iso_signal") == signal, iso("iso_signal") - signal)


def test_counters():
    section("packet counters")

    def counts():
        return [int(read(p) or -1) for p in (AUDIO + "packets_sent", AUDIO + "packets_missed",
                                             "/sys/module/dummy_hcd/parameters/iso_packets")]
    with streaming() as stream:
        before = counts()
        check("stream starts", stream.start())
        miss(37)
        audible()
        stream.alt(0)
        sent, missed, taken = (b - a for a, b in zip(before, counts()))
        check("packets_sent is what the host took", sent == taken > 100, f"{sent}, {taken}")
        check("packets_missed is what was injected", missed == 37, missed)
        check("read-only", os.stat(AUDIO + "packets_sent").st_mode & 0o777 == 0o444
              if os.path.exists(AUDIO + "packets_sent") else False)
        time.sleep(0.5)
        check("both stand still at alternate setting 0", [b - a for a, b in zip(before, counts())] == [sent, missed, taken])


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
    udc_delay(200)      # a completion is still running when the driver unbinds
    time.sleep(0.05)
    rc, out = run("modprobe", "-r", "g_ipod_gadget")
    check("g_ipod_gadget unloads while streaming", rc == 0, out)
    rc, out = run("modprobe", "-r", "g_ipod_audio")
    check("g_ipod_audio unloads", rc == 0, out)
    udc_delay(0)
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


def test_config_paths():
    section("configuration 1 (mass storage, probed by usb-storage) before configuration 2")

    def select(dev, value):
        try:
            return select_config(dev, value)
        except OSError as e:
            return f"{e.strerror} ({read(dev + '/bConfigurationValue')!r})"

    def wedge_bulk_in(dev):
        """As on the Pi before the switch (dwc2 logged sethalt(ep1in, 1) with no command error):
        an invalid CBW makes f_mass_storage wedge bulk-in 0x81 until a Bulk-Only reset, which the
        host does not send. Returns the endpoint's GET_STATUS (1: halted)."""
        write("/sys/bus/usb/drivers/usb-storage/unbind", os.path.basename(dev) + ":1.0")
        bus, num = (int(read(f"{dev}/{n}")) for n in ("busnum", "devnum"))
        fd = os.open(f"/dev/bus/usb/{bus:03}/{num:03}", os.O_RDWR)
        cbw = ctypes.create_string_buffer(b"XXXX" + bytes(27), 31)     # bad signature
        status = ctypes.create_string_buffer(2)
        usbdevfs_control, usbdevfs_bulk = 0xC0185500, 0xC0185502
        try:
            fcntl.ioctl(fd, usbdevfs_bulk, struct.pack("=IIIxxxxQ", 0x02, 31, 1000, ctypes.addressof(cbw)))
            time.sleep(0.5)     # f_mass_storage reads the CBW in its own thread
            fcntl.ioctl(fd, usbdevfs_control, struct.pack("=BBHHHIxxxxQ", 0x82, 0, 0, 0x81, 2, 1000,
                                                          ctypes.addressof(status)))
        finally:
            os.close(fd)
        return status.raw[0]

    with dummy(iso_ep=1):
        modprobe()
        with opened_iap0() as (iap, dev):
            print("host chose configuration", repr(read(dev + "/bConfigurationValue")))
            for path in ((1, 2), (1, "wedge", 2), (1, "wedge", 0, 2), (1, 0, 2), (2, 1, 2)):
                name = " -> ".join(map(str, path))
                dmesg()
                got = []
                for value in path:
                    if value == "wedge":
                        check(f"{name}: bulk-in wedged", wedge_bulk_in(dev) == 1)
                        continue
                    got.append(select(dev, value))
                    if value == 1:
                        # usb-storage probes the LUN, which has no medium.
                        wait_for(lambda: glob.glob(dev + "/*:1.0/host*/target*/*:*/block"), 5)
                        time.sleep(1)
                log = dmesg()
                print(name, "->", got)
                print("\n".join(re.findall(r"^.*(?:usb-storage|scsi|sd \d|set_alt|ipod_\w+_disable|halt).*$", log, re.M)))
                if not check(f"{name}: configuration 2 selected", got[-1] == "2", got):
                    continue
                check(f"{name}: interfaces", config_interfaces(dev) == ["01", "01", "03"], config_interfaces(dev))
                hid_exchange(iap, dev)
                stream = Stream(dev)
                check(f"{name}: alternate setting 1 plays", stream.start())
                stream.close()


def test_patched():
    test_config_paths()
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
    test_rate_and_silence()
    for name in STREAM_TESTS:
        if name != "unload":
            STREAM_TESTS[name]()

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
            # Which allocation is the nth depends on the slab state, so try around each failure point.
            def hid_fails(n):
                dmesg()
                load_failing_nth(n)
                failed = state()["function"] == "" and "cannot add function ipod_hid" in dmesg()
                run("modprobe", "-r", "g_ipod_gadget")
                return failed
            near = sorted({m for n in hid for m in range(n - 4, n + 5)}, reverse=True)
            check("HID bind failed again", any(hid_fails(n) for n in near))
            run("modprobe", "g_zero")
            check("another gadget connects after a failed HID bind",
                  wait_for(lambda: read(UDC + "/state") == "configured", 15), read(UDC + "/state"))
            run("modprobe", "-r", "g_zero")

    test_unload_while_streaming()
    kernel_checks()


def kernel_checks():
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


# Each of these also runs alone against the driver without patches 0005 and later, and must fail.
# "unload" is the last one.
STREAM_TESTS = {"start": test_start, "queue": test_queue, "switch": test_switch, "pcm": test_pcm,
                "app": test_app, "unplug": test_unplug, "counters": test_counters,
                "watchdog": test_watchdog, "idle": test_idle, "unload": test_unload_while_streaming}


def test_regress():
    """Print the first kernel report in full: it is the evidence that the test finds the defect."""
    STREAM_TESTS[sys.argv[2]]()
    log = kernel_log + run("dmesg")[1]
    report = re.search(r"^.*(?:BUG:|WARNING:|Oops)(?:.*\n){1,45}", log, re.M)
    if report:
        print(report.group(0))
    kernel_checks()


if __name__ == "__main__":
    os.sched_setaffinity(0, {0})    # the completions run on CPU 1
    write("/proc/sys/kernel/printk", "1")   # keep the console for this script; panics still print
    print("kernel", KVER, "variant", sys.argv[1])
    write("/sys/kernel/debug/kmemleak", "clear")
    {"unpatched": test_unpatched, "patched": test_patched, "regress": test_regress}[sys.argv[1]]()
    print("\nEND", flush=True)
