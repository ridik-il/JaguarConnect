# Installation

Target: Raspberry Pi Zero 2 W, Raspberry Pi OS Lite 64-bit (Bookworm). Nothing here has run on hardware yet; see [COMPATIBILITY.md](COMPATIBILITY.md).

## 1. Flash the card

Image (latest Bookworm Lite arm64 on the official download server on 2026-12-17; the current default image there is Trixie, which this project does not target):

- File: `2025-05-13-raspios-bookworm-arm64-lite.img.xz` (443,120,736 bytes)
- URL: https://downloads.raspberrypi.com/raspios_lite_arm64/images/raspios_lite_arm64-2025-05-13/2025-05-13-raspios-bookworm-arm64-lite.img.xz
- SHA-256: `62d025b9bc7ca0e1facfec74ae56ac13978b6745c58177f081d39fbb8041ed45` (from the `.sha256` file next to the image)

Verify before flashing:

```
echo "62d025b9bc7ca0e1facfec74ae56ac13978b6745c58177f081d39fbb8041ed45  2025-05-13-raspios-bookworm-arm64-lite.img.xz" | sha256sum -c -
```

It must print `OK`. Recheck the hash against the download server's `.sha256` file if the file is ever re-downloaded.

In Raspberry Pi Imager choose "Use custom" and select the file. Then open the Customisation tab. Per the [Imager documentation](https://www.raspberrypi.com/documentation/computers/imager.html#os-customisation) it can preconfigure hostname, locale, user and password, Wi-Fi and SSH:

- User: your own username and a strong password (not a shared default).
- Remote access: enable SSH, choose "Use public key authentication", paste your public key. Do not choose password authentication.
- Wi-Fi: your home or workshop network, for setup only. The car needs no Wi-Fi: Bluetooth is the only radio that must work there.
- Hostname and locale as you like.

[assumed: the Customisation tab appears for a custom image of this age. If it does not, boot once with a keyboard and screen and use `sudo raspi-config` to set the user, Wi-Fi and SSH, then switch SSH to keys only as in the checklist below.]

Boot, `ssh` in, then `sudo apt update && sudo apt full-upgrade` and `sudo reboot`. Reboot matters: the DKMS build must target the kernel you keep running.

## 2. Install

The Pi needs internet access during install (apt and GitHub). The USB data port is switched to peripheral mode, so use Wi-Fi for SSH, not USB networking.

```
git clone <this repo> JaguarConnect && cd JaguarConnect
sudo deploy/install.sh --dry-run                      # prints every step, changes nothing
sudo deploy/install.sh --binary /path/to/jaguarconnect  # arm64 build of the app
sudo reboot
```

The installer is idempotent. Without `--binary` it expects `/usr/local/bin/jaguarconnect` to exist already.

What it does:

| Step | Detail |
|---|---|
| Packages | `bluez` (5.66), `bluez-alsa-utils` (4.0.0-2), `alsa-utils`, `libasound2-plugins`, `dkms`, `git`, `build-essential`, `linux-headers-rpi-v8` |
| Kernel modules | Fetches [oandrew/ipod-gadget](https://github.com/oandrew/ipod-gadget) (MIT) at pinned commit `ece6b7b0b29dacb7be0cf9f6436fc390892969e8` and builds `g_ipod_audio`, `g_ipod_hid`, `g_ipod_gadget` with DKMS |
| Boot | Appends `dtoverlay=dwc2,dr_mode=peripheral` to `/boot/firmware/config.txt` |
| Bluetooth | `AutoEnable=true`, `DiscoverableTimeout=180`, `PairableTimeout=180`; pairing closed at boot |
| Services | `jaguarconnect-gadget` (restarts on failure), `bluealsa` (A2DP sink only), `bluealsa-aplay-ipod`, `jaguarconnect`, reconnect timer |
| User | System user `jaguarconnect`, in groups `bluetooth` and `audio`; udev rule gives it `/dev/iap0` |

Package names and versions were checked against the Raspberry Pi archive (`archive.raspberrypi.com/debian`, bookworm, arm64) and Debian bookworm package indexes on 2026-12-17. At that date `linux-headers-rpi-v8` pointed at kernel `6.12.119+rpt-rpi-v8`.

### Kernel headers and rebuilds

`linux-headers-rpi-v8` is a metapackage that depends on the headers for the current `rpi-v8` kernel, so every kernel upgrade brings matching headers. DKMS rebuilds the modules on each kernel install. Check with `dkms status` (expect `ipod-gadget/ece6b7b ... installed` for the running kernel). Manual rebuild:

```
sudo dkms install --force -m ipod-gadget -v ece6b7b -k "$(uname -r)"
```

`install.sh` exits with "kernel headers for <kernel> not installed; reboot into the new kernel and re-run install.sh" if `/lib/modules/<kernel>/build` is missing, and warns if the running kernel is not a `+rpt-rpi-v8` kernel. Whether the pinned sources compile against 6.12.119 is untested: the upstream HEAD adds support for 6.12.34 and later, but the build has not run here.

### bluez-alsa

Bookworm packages it as `bluez-alsa-utils`, so no source build is needed. If the package is ever unavailable, build upstream tag `v4.3.1` (tag object `0d229a09...`, commit `f11569451b98a765adf9abc081632bb013f89f57`) from [arkq/bluez-alsa](https://github.com/arkq/bluez-alsa) with `--enable-systemd`; this path is not scripted or tested. The Debian build has no AAC encoder dependency, so expect SBC [assumed: check the codec in `bluealsa-aplay -v` on hardware day].

## 3. Pair the iPhone

Pairing is closed by default. BlueZ 5.66 is pairable only while an agent is registered or `AlwaysPairable` is set; neither is true at boot ([bluez 5.66 `main.conf`](https://github.com/bluez/bluez/blob/5.66/src/main.conf), [`adapter.c`](https://github.com/bluez/bluez/blob/5.66/src/adapter.c)). The installer also sets `PairableTimeout = 180` and `DiscoverableTimeout = 180` in `/etc/bluetooth/main.conf`, so BlueZ closes the window by itself after three minutes even if your SSH session drops.

Open a window over SSH:

```
sudo jaguarconnect-pair 120      # at most 180 seconds
```

On the iPhone, open Settings > Bluetooth and select the Pi. When the window ends the script trusts the paired phone (needed so A2DP connections are accepted without an agent). `jaguarconnect-reconnect.timer` asks trusted phones to connect every 30 s; the iPhone normally reconnects by itself.

Test the scripts without hardware: `deploy/test/run.sh` (stub `bluetoothctl`; covers reconnect of a trusted phone, untrusted device ignored, no controller yet, and window open/close). These tests do not prove pairing works with a real iPhone.

## 4. First-boot hardening checklist

- [ ] SSH: public keys only (`PasswordAuthentication no`), no default or shared user.
- [ ] Imager-created user has a strong password; `sudo` use is expected.
- [ ] `ss -ltn` shows only SSH on external addresses. The app's HTTP interface listens on `127.0.0.1:8080`; reach it with `ssh -L 8080:127.0.0.1:8080`.
- [ ] Optional: `sudo apt install nftables` and allow only TCP 22 inbound.
- [ ] Wi-Fi: turn it off before the car (`dtoverlay=disable-wifi`, [overlays README](https://github.com/raspberrypi/linux/blob/rpi-6.12.y/arch/arm/boot/dts/overlays/README)) once setup is verified; Bluetooth stays on.
- [ ] No keys, passwords or SD images in Git (`.gitignore` covers `.env`, `build/`, `dist/`).

## 5. Traces, rollback, uninstall

Protocol traces: the service runs with `--trace-dir /var/lib/jaguarconnect/traces`; `systemd-tmpfiles` deletes files older than 14 days. `jaguarconnect-diag` lists the newest trace file names, not their contents. Trace contents may include track titles, so share them deliberately. Copy them off the Pi:

```
scp -r <user>@<pi-host>:/var/lib/jaguarconnect/traces ./traces      # as a user that can read them
# or: sudo tar -C /var/lib/jaguarconnect -czf /tmp/traces.tgz traces
```

Rollback: when `install.sh --binary NEW` replaces a different existing binary, it first saves the old binary and unit files in `/usr/local/lib/jaguarconnect.prev`. `sudo deploy/install.sh --rollback` restores them and restarts the service. Only one previous version is kept; re-running with the same binary keeps the snapshot.

Uninstall: `sudo deploy/install.sh --uninstall` removes units, scripts, binary, the DKMS module, the udev, ALSA, journald and tmpfiles config and the `dwc2` overlay line. It keeps the traces, the `jaguarconnect` user, installed packages, Bluetooth bonds and the `main.conf` timeouts. Reboot afterwards. `--dry-run` works with both options.

## 6. Optional: power-loss robustness

Default is a normal writable root with logs in RAM (journald `Storage=volatile`). A full read-only root is opt-in:

`sudo raspi-config` > Performance Options > Overlay File System (sets `overlayroot=tmpfs` on the kernel command line; the menu also offers a read-only boot partition). See [raspi-config source](https://github.com/RPi-Distro/raspi-config/blob/bookworm/raspi-config).

Caveats:
- The overlay upper layer is RAM, so `/var/lib/bluetooth` (the bond with the phone) is lost on each reboot. Pair-at-every-boot is not workable; before enabling, move `/var/lib/bluetooth` to a separate writable partition. [assumed: not tested]
- raspi-config warns when RAM is 256 MB or less; the Zero 2 W has 512 MB.
- Disable the overlay again before running `apt` or DKMS rebuilds.
