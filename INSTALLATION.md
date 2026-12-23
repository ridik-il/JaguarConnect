# Installation

Target: Raspberry Pi Zero 2 W, Raspberry Pi OS Lite 64-bit (Bookworm). Nothing here has run on hardware yet; see [COMPATIBILITY.md](COMPATIBILITY.md).

Three routes, in order of preference:

1. **Image**: flash `jaguarconnect-v0.1.0-rc1-arm64.img.xz`. Everything is installed; the Pi needs no network.
2. **Offline bundle**: flash the pinned stock image, copy `jaguarconnect-install.tar.gz` to the Pi, run `install.sh --offline`.
3. **Online installer**: any Bookworm Lite arm64 Pi with internet access; builds the kernel modules with DKMS.

All three use the same `deploy/install.sh`, the same patched module sources (`deploy/kernel/patches`) and the same configuration. The installer checks every prerequisite first and stops before it changes anything if one is missing, damaged or for another system.

Keep the image and the bundle private: the terms for passing them on are not settled yet ([THIRD_PARTY.md](THIRD_PARTY.md)). SSH on the image accepts keys only, so have a public key ready before flashing.

Pinned inputs (checked 2026-12-17):

| Input | Value |
|---|---|
| Base image | `2025-05-13-raspios-bookworm-arm64-lite.img.xz`, 443,120,736 bytes, SHA-256 `62d025b9bc7ca0e1facfec74ae56ac13978b6745c58177f081d39fbb8041ed45` ([download](https://downloads.raspberrypi.com/raspios_lite_arm64/images/raspios_lite_arm64-2025-05-13/2025-05-13-raspios-bookworm-arm64-lite.img.xz)) |
| Kernel | `linux-image-rpi-v8`, `linux-headers-rpi-v8` `1:6.12.119-1+rpt1` (kernel `6.12.119+rpt-rpi-v8`), held |
| Packages | `bluez` 5.66 (already in the base image), `bluez-alsa-utils` 4.0.0-2, `libasound2-plugins` 1.2.7.1-1 |
| Kernel modules | [oandrew/ipod-gadget](https://github.com/oandrew/ipod-gadget) at `ece6b7b0b29dacb7be0cf9f6436fc390892969e8` with the patches in `deploy/kernel/patches`, prebuilt for `6.12.119+rpt-rpi-v8` |

The default image on the download server is now Trixie, which this project does not target.

## 1. Image (recommended)

### Verify

A release is `jaguarconnect-v0.1.0-rc1-arm64.img.xz`, its `.sha256`, and a `.manifest` (commit, kernel, package versions, uncompressed size and SHA-256). Images built from an uncommitted tree are named `...-rc1-dev-...` and are for testing only.

```
shasum -a 256 -c jaguarconnect-v0.1.0-rc1-arm64.img.xz.sha256     # macOS; must print OK
sha256sum -c jaguarconnect-v0.1.0-rc1-arm64.img.xz.sha256         # Linux
```

### Flash with Raspberry Pi Imager 2.x (macOS or Linux)

Imager 2.x offers no customisation (user, SSH key, Wi-Fi) for a plain "Use custom" image, because it cannot tell which format the image expects ([rpi-imager v2.1.0, `doc/os_customisation_formats.md`](https://github.com/raspberrypi/rpi-imager/blob/v2.1.0/doc/os_customisation_formats.md)). A manifest next to the image tells it:

1. Put the `.img.xz` and `deploy/image/imager-manifest.py` in one folder on the computer that writes the card, and do not move the image afterwards: the manifest holds its full path.
2. In a terminal in that folder (the script takes a few minutes; it needs `python3`, which macOS installs with `xcode-select --install`):

   ```
   python3 imager-manifest.py jaguarconnect-v0.1.0-rc1-arm64.img.xz
   ```

3. Double-click the new `jaguarconnect-v0.1.0-rc1-arm64.rpi-imager-manifest`. If Imager does not open it, use App Options > Content Repository > Edit > Use custom file, or `rpi-imager --repo FILE` on Linux ([Imager's own description](https://github.com/raspberrypi/rpi-imager/blob/v2.1.0/doc/local_json/README.md)).
4. Choose Raspberry Pi Zero 2 W, the JaguarConnect entry and the card, then set:
   - Hostname: `jaguarconnect`.
   - User: your own username and a strong password (console and `sudo`).
   - Wi-Fi: the network you will use in the car (phone hotspot or travel router, see [HARDWARE_DAY.md](HARDWARE_DAY.md)) and its country. Add more later with `nmcli`.
   - SSH: on, with **public-key authentication**; paste your public key (`cat ~/.ssh/id_ed25519.pub`). The image refuses password logins even if Imager is set to allow them.
5. Write the card. Imager checks it against the checksum in the manifest.

The script and the manifest were tested on Linux and against Imager's JSON schema. They have NOT been tested on macOS or opened in Imager. If step 3 or 4 does not offer the customisation, use the next section.

Imager 1.x treats every local file as a Bookworm image, so "Use custom" works there without a manifest.

### Flash without customisation (headless fallback)

1. Write the image with Imager: "Use custom", choose the `.img.xz`, no customisation. On Linux this also works: `xz -dc IMAGE.img.xz | sudo dd of=/dev/sdX bs=4M conv=fsync status=progress`.
2. Remove the card and insert it again. The boot partition appears as `bootfs` (`/Volumes/bootfs` on macOS).
3. Save the text below as `custom.toml` in the top folder of that partition, with your values, as plain text.
4. Eject the card, then put it in the Pi.

```toml
config_version = 1

[system]
hostname = "jaguarconnect"

[user]
name = "<your-username>"

[ssh]
enabled = true
password_authentication = false
authorized_keys = [ "<contents of your ~/.ssh/id_ed25519.pub>" ]

[wlan]
ssid = "<hotspot SSID>"
password = "<hotspot passphrase>"
password_encrypted = false
hidden = false
country = "<two-letter country code>"

[locale]
timezone = "<Region/City>"
```

The stock first-boot script applies the file once and deletes it ([`init_config`](https://github.com/RPi-Distro/raspberrypi-sys-mods/blob/bookworm/usr/lib/raspberrypi-sys-mods/init_config)). Without a password the user can log in only with the SSH key, and stock Raspberry Pi OS lets this user run `sudo` without one. For a console login, set a password later with `sudo passwd <your-username>`.

The Wi-Fi passphrase sits on the card in clear text until the first boot, so keep the card private until then. The boot-partition files `ssh` and `userconf.txt` are not enough on this image (they install no key), and `wpa_supplicant.conf` is not supported from Bookworm on ([Raspberry Pi headless guide](https://github.com/raspberrypi/documentation/blob/7b2ec07b505295d3d5c40c6c28024d60f6ad3669/documentation/asciidoc/computers/configuration/headless.adoc)).

### First boot

The first boot grows the root file system to fill the card, applies the customisation and reboots once or twice; allow up to five minutes. Then:

```
ssh <your-username>@jaguarconnect.local
```

`avahi-daemon` is installed and enabled in the base Lite image, so `.local` names resolve on networks that pass mDNS. If yours does not, take the address from the hotspot's client list. Nothing else needs installing: pair the phone (section 4).

### Building from source

To build the image, bundle, `dist/SHA256SUMS` and `dist/manifest.json` yourself from a clean commit:

```
deploy/release.sh
```

The image step needs Docker with a privileged container and the aarch64 binfmt handler; see [docs/image-build.md](docs/image-build.md). `--skip-image` builds only the binary and bundle, without privileges.

## 2. Offline install bundle

Use this if the image does not boot or cannot be customised. Flash the **pinned stock base image** (table above) and set it up as in section 1. Imager needs a manifest for this local image too: run `imager-manifest.py` on it; its entry says JaguarConnect, but the image is stock. Do not run `apt full-upgrade` first: the bundle contains what that exact image lacks, and a newer system may need downgrades, which apt refuses.

```
shasum -a 256 -c jaguarconnect-install.tar.gz.sha256             # on your computer: OK
scp jaguarconnect-install.tar.gz <your-username>@jaguarconnect.local:
ssh <your-username>@jaguarconnect.local
tar -xzf jaguarconnect-install.tar.gz
cd jaguarconnect-install
cat MANIFEST                                                     # label, commit, kernel
sudo deploy/install.sh --offline --dry-run
sudo deploy/install.sh --offline
sudo reboot
```

Copy the `.tar.gz` and unpack it on the Pi, not on the Mac. `install.sh` checks every file against `SHA256SUMS`, the modules against `BUILDINFO`, the kernel version and the patches, and that the app runs, before it changes anything.

`--offline` installs the bundled `.deb` files with `apt-get install`, apt sources switched off so nothing is downloaded, and holds `linux-image-rpi-v8`, `linux-headers-rpi-v8`, the versioned `6.12.119+rpt-rpi-v8` packages, and the same four for `rpi-2712`. The 2712 kernel package carries the Zero 2 W device tree (`bcm2710-rpi-zero-2-w.dtb`) and `dwc2.dtbo`, and the firmware hook copies the newest kernel's set to `/boot/firmware`, so it must not move either. It installs the prebuilt modules into `/lib/modules/6.12.119+rpt-rpi-v8/updates/jaguarconnect/` and runs `depmod`. The Pi boots the new kernel after the reboot. If `MANIFEST` says `-dev`, the bundle was built from an uncommitted tree.

The holds stop `apt upgrade` from moving the kernel away from the modules. To change the kernel on purpose, release the holds (`--uninstall` does) and use the online installer, or rebuild the bundle for the new kernel.

## 3. Online installer (fallback)

Needs internet access on the Pi (apt and GitHub). The USB data port is switched to peripheral mode, so use Wi-Fi for SSH, not USB networking.

```
sudo apt update && sudo apt full-upgrade && sudo reboot      # DKMS must target the kernel you keep running
git clone <this repo> JaguarConnect && cd JaguarConnect
sudo deploy/install.sh --dry-run --binary ~/jaguarconnect-linux-arm64   # prints every step, changes nothing
sudo deploy/install.sh --binary ~/jaguarconnect-linux-arm64
sudo reboot
```

The app is not built on the Pi. On a computer with Go, run `make build-arm64` and copy `dist/jaguarconnect-linux-arm64` to the Pi with `scp`; it is also in the bundle, under `dist/`. Later runs may leave `--binary` out to keep the installed app. If `dist/modules/<running kernel>/` has prebuilt modules, they are used; otherwise DKMS builds them.

| Step | Detail |
|---|---|
| Packages | `bluez`, `bluez-alsa-utils`, `alsa-utils`, `libasound2-plugins`; for DKMS also `dkms`, `git`, `build-essential`, `linux-headers-rpi-v8` |
| Kernel modules | Fetches ipod-gadget at the pinned commit, applies `deploy/kernel/patches/*.patch` and builds `g_ipod_audio`, `g_ipod_hid`, `g_ipod_gadget` with DKMS. The DKMS version names the patch set (`ece6b7b-p<hash>`); other versions are removed |
| Boot | Adds `dtoverlay=dwc2,dr_mode=peripheral` under `[all]` to `/boot/firmware/config.txt`, between `# JaguarConnect begin` and `end`. Another `dwc2` line that applies to the Zero 2 W is switched off with `#jc# `; lines for other boards stay |
| Bluetooth | In `main.conf`, between the same markers: `AutoEnable=true`, `DiscoverableTimeout=180`, `PairableTimeout=180`; pairing closed at boot |
| Services | `jaguarconnect-gadget` (checks that the gadget is bound to the USB controller; retries every 30 s), `bluealsa` (A2DP sink only), `bluealsa-aplay-ipod`, `jaguarconnect`, reconnect timer, `jaguarconnect-uptime` (how long each boot ran: `/var/lib/jaguarconnect/uptime-*`); the stock `bluealsa-aplay` is disabled. A drop-in restarts `bluetooth.service` after a crash |
| User | System user `jaguarconnect`, in groups `bluetooth` and `audio`; a udev rule gives it `/dev/iap0` |

### Kernel headers and rebuilds

`linux-headers-rpi-v8` depends on the headers for the current `rpi-v8` kernel, so each kernel upgrade brings matching headers and DKMS rebuilds the modules. Check with `dkms status` (expect `ipod-gadget/ece6b7b-p<hash> ... installed` for the running kernel). Manual rebuild:

```
sudo dkms install --force -m ipod-gadget -v ece6b7b-p<hash> -k "$(uname -r)"     # version from dkms status
```

`install.sh` exits with "kernel headers for <kernel> not installed; reboot into the new kernel and re-run install.sh" if `/lib/modules/<kernel>/build` is missing, and refuses a kernel that is not `+rpt-rpi-v8`.

### bluez-alsa

Bookworm packages it as `bluez-alsa-utils`, so no source build is needed. If the package is ever unavailable, build upstream tag `v4.3.1` (commit `f11569451b98a765adf9abc081632bb013f89f57`) from [arkq/bluez-alsa](https://github.com/arkq/bluez-alsa) with `--enable-systemd`; this path is not scripted or tested. The Debian build has no AAC encoder dependency, so expect SBC [assumed: check the codec in `bluealsa-aplay -v` on hardware day].

## 4. Pair the iPhone

Pairing is closed by default. BlueZ 5.66 is pairable only while an agent is registered or `AlwaysPairable` is set; neither is true at boot ([bluez 5.66 `main.conf`](https://github.com/bluez/bluez/blob/5.66/src/main.conf), [`adapter.c`](https://github.com/bluez/bluez/blob/5.66/src/adapter.c)). `main.conf` sets `PairableTimeout = 180` and `DiscoverableTimeout = 180`, so BlueZ closes the window by itself after three minutes even if your SSH session drops.

```
sudo jaguarconnect-pair 120      # at most 180 seconds
```

On the iPhone, open Settings > Bluetooth and select "Jaguar Connect". The window closes when a phone has paired. Only that phone is trusted and stored in `/etc/jaguarconnect/phones`. `--list` shows it, `--select` switches to another paired phone, `--remove` forgets it. Pairing and `--select` also disconnect the previous phone and any other connected phone, because the car's buttons control the phone that has the audio; keyboards and the like stay connected. `Configured phone: ...` appears only when the new phone is connected and trusted and the others are neither. Otherwise the script lists what is wrong and fails. To pair a phone again, forget "Jaguar Connect" on the iPhone and run `--remove` first.

The iPhone normally reconnects by itself. `jaguarconnect-reconnect.timer` also asks the phone to connect: 12 s after boot, then every 30 s for 10 minutes after boot, a disconnect or a USB state change, then every 5 minutes.

`deploy/test/bluetooth.sh` tests these scripts with stubs. It does not show that pairing works with a real iPhone.

## 5. Hardening checklist

- [ ] SSH: public keys only. The image enforces this; on the other routes set `PasswordAuthentication no`.
- [ ] No default or shared user; your user has a strong password.
- [ ] `ss -ltn` shows only SSH on external addresses. The app's HTTP interface listens on `127.0.0.1:8080`; reach it with `ssh -L 8080:127.0.0.1:8080`.
- [ ] Optional: `sudo apt install nftables` and allow only TCP 22 inbound.
- [ ] Wi-Fi stays on: it is how you reach the Pi in the car. Turning it off (`dtoverlay=disable-wifi`, [overlays README](https://github.com/raspberrypi/linux/blob/rpi-6.12.y/arch/arm/boot/dts/overlays/README)) is an optional later step, once the car works without SSH.
- [ ] No keys, passwords, `custom.toml` or SD images in Git (`.gitignore` covers `.env`, `build/`, `dist/`, `*.img`, `*.img.xz`).

## 6. Traces, rollback, uninstall

Protocol traces: the service runs with `--trace-dir /var/lib/jaguarconnect/traces`. A trace file is created at the first HID report from the host, not when the service starts. Each file stops at 16 MiB, and the oldest files are deleted only when the total would exceed 64 MiB; there is no age limit. `jaguarconnect-diag` records the trace file names and their total size, not their contents. Traces may contain track titles, so share them deliberately. To copy them off the Pi:

```
scp -r <your-username>@jaguarconnect.local:/var/lib/jaguarconnect/traces ./traces   # as a user that can read them
# or: sudo tar -C /var/lib/jaguarconnect -czf /var/tmp/traces.tgz traces
```

### If an install stops half-way

Fix the error it printed and run the same command again; repeating is safe. Or go back with `--rollback` (after a failed upgrade) or `--uninstall` (after a failed first install). The last lines of the output say which one applies.

### Upgrading a development build

Builds up to commit `cf0c738` kept the backup of your files in another layout. `install.sh`, also with `--rollback`, `--uninstall` or `--dry-run`, refuses to run over one and changes nothing. Remove the old build with its own installer, in a Git checkout of this repository, and then install:

```
git show cf0c738:deploy/install.sh >old-install.sh && sudo bash old-install.sh --uninstall
```

A freshly flashed card is not affected.

### Rollback

When `install.sh` is about to change an installed version, it first saves that version in `/usr/local/lib/jaguarconnect.prev`. `sudo <deploy>/install.sh --rollback`, then a reboot, brings it back. One previous version is kept. `<deploy>` is the `deploy` folder you installed from, or `/opt/jaguarconnect/deploy` on the image.

| Rolled back | Not rolled back |
|---|---|
| App, scripts, systemd units and drop-ins | Packages, the kernel and its holds |
| Kernel modules (prebuilt or DKMS-built `.ko` files) | The DKMS source tree: it stays at the newer version and is used again at the next kernel upgrade |
| udev rules, `/etc/asound.conf`, journald and tmpfiles settings | `config.txt`, BlueZ `main.conf` |
| | Bluetooth bonds, `/etc/jaguarconnect/phones`, traces |

### Uninstall

`sudo <deploy>/install.sh --uninstall`, then a reboot. It removes every file it installed, the modules (prebuilt and DKMS), the phone list, and its lines in `config.txt` and `main.conf`; your own lines and later edits stay. It restores an `/etc/asound.conf` that was there before and `bluealsa-aplay.service` if it was enabled, and releases only the kernel holds it set itself.

It does not delete `/etc/modprobe.d/jaguarconnect.conf`, which you may have made by hand on hardware day. It tells you when the file exists, because its options also apply to a later install.

It keeps the traces, the `jaguarconnect` user, installed packages, the kernel and Bluetooth bonds, and on the image also the hostname and the key-only SSH setting. Copies of `config.txt` and `main.conf` from before the first install are in `/usr/local/lib/jaguarconnect.orig` until then. `--dry-run` works with both options.

## 7. Power and power loss

Power the Pi from **one** source. In the car that is the data port (the micro-USB port nearer the mini-HDMI port), whose 5 V line feeds the Pi's 5 V rail. Do not connect the PWR port at the same time: the two supplies would be wired together. Details and sources: [COMPATIBILITY.md](COMPATIBILITY.md#power).

The root file system stays writable, with logs in RAM (journald `Storage=volatile`), and `cmdline.txt` keeps the stock `fsck.repair=yes`. The read-only overlay file system stays **off** until Bluetooth bond persistence has been checked on hardware: its RAM upper layer would lose `/var/lib/bluetooth`, so the phone would need pairing after every boot. To try it later: `sudo raspi-config` > Performance Options > Overlay File System ([raspi-config source](https://github.com/RPi-Distro/raspi-config/blob/bookworm/raspi-config)), after moving `/var/lib/bluetooth` to a writable partition [assumed: not tested]. Turn the overlay off again before running `apt` or DKMS.
