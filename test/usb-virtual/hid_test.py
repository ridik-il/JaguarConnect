"""Guest-side HID transport check. Holds /dev/iap0 open (the gadget binds on
open), waits for the host-side hidraw node, then sends one report each way.
Writes progress to /tmp/hid.status and keeps iap0 open until killed."""
import glob
import os
import select
import time

def say(msg):
    print("HID:", msg, flush=True)
    with open("/tmp/hid.status", "a") as f:
        f.write(msg + "\n")

def rd(fd, timeout, size=256):
    r, _, _ = select.select([fd], [], [], timeout)
    return os.read(fd, size) if r else None

iap = os.open("/dev/iap0", os.O_RDWR | os.O_NONBLOCK)
say("iap0 opened")
node = None
tried = []
for i in range(60):
    for n in sorted(glob.glob("/dev/hidraw*")):
        node = n
    if node:
        break
    time.sleep(1)
    if i == 15 and os.path.exists("/root/switch-config"):
        # (opt-in: it panics the guest, see results) Linux binds the first configuration (mass storage); select the HID one by hand.
        say("no hidraw after 15 s; host bound: " + open("/sys/bus/usb/devices/1-1/bConfigurationValue").read().strip())
        for v in ("2", "1"):
            try:
                open("/sys/bus/usb/devices/1-1/bConfigurationValue", "w").write(v)
            except OSError as e:
                say("select config %s: %s" % (v, e))
                continue
            time.sleep(4)
            if glob.glob("/dev/hidraw*"):
                say("hidraw appeared after selecting config " + v)
                break
if not node:
    say("FAIL no hidraw node (holding iap0 open for descriptor dump)")
    while True:
        time.sleep(60)
say("hidraw node " + node)
hid = os.open(node, os.O_RDWR | os.O_NONBLOCK)
time.sleep(2)

# device -> host: input report ID 1 carries 12 data bytes
dev2host = bytes([0x01]) + bytes(range(0xA0, 0xAC))
os.write(iap, dev2host)
got = rd(hid, 10)
say("dev->host sent %s got %s %s" % (dev2host.hex(), got.hex() if got else None,
    "PASS" if got == dev2host else "FAIL"))

# host -> device: output report ID 5 carries 8 data bytes
host2dev = bytes([0x05]) + bytes(range(0x10, 0x18))
os.write(hid, host2dev)
got = rd(iap, 10)
say("host->dev sent %s got %s %s" % (host2dev.hex(), got.hex() if got else None,
    "PASS" if got == host2dev else "FAIL"))
say("done")
while True:
    time.sleep(60)
