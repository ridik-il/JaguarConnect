# Installation

Target: Raspberry Pi Zero 2 W, Raspberry Pi OS Lite 64-bit (Bookworm). Nothing here has run on hardware yet; see [COMPATIBILITY.md](COMPATIBILITY.md).

Three routes, in order of preference:

1. **Image**: flash `jaguarconnect-v0.1.0-rc1-arm64.img.xz`. Everything is installed; the Pi needs no network.
2. **Offline bundle**: flash the pinned stock image, copy `jaguarconnect-install.tar.gz` to the Pi, run `install.sh --offline`.
3. **Online installer**: any Bookworm Lite arm64 Pi with internet access; builds the kernel modules with DKMS.

All three use the same `deploy/install.sh`. SSH on the image accepts keys only, so have a public key ready before flashing.

Pinned inputs (checked 2026-12-17):

| Input | Value |
|---|---|
| Base image | `2025-05-13-raspios-bookworm-arm64-lite.img.xz`, 443,120,736 bytes, SHA-256 `62d025b9bc7ca0e1facfec74ae56ac13978b6745c58177f081d39fbb8041ed45` ([download](https://downloads.raspberrypi.com/raspios_lite_arm64/images/raspios_lite_arm64-2025-05-13/2025-05-13-raspios-bookworm-arm64-lite.img.xz)) |
| Kernel | `linux-image-rpi-v8`, `linux-headers-rpi-v8` `1:6.12.119-1+rpt1` (kernel `6.12.119+rpt-rpi-v8`), held |
| Packages | `bluez` 5.66 (already in the base image), `bluez-alsa-utils` 4.0.0-2, `libasound2-plugins` 1.2.7.1-1 |
| Kernel modules | [oandrew/ipod-gadget](https://github.com/oandrew/ipod-gadget) at `ece6b7b0b29dacb7be0cf9f6436fc390892969e8`, prebuilt for `6.12.119+rpt-rpi-v8` |

The default image on the download server is now Trixie, which this project does not target.

## 1. Image (recommended)

### Verify

A release is `jaguarconnect-v0.1.0-rc1-arm64.img.xz`, its `.sha256`, and a `.manifest` (commit, kernel, package versions, uncompressed size and SHA-256). Images built from an uncommitted tree are named `...-rc1-dev-...` and are for testing only.

```
sha256sum -c jaguarconnect-v0.1.0-rc1-arm64.img.xz.sha256     # must print OK
```

### Flash with Raspberry Pi Imager

Imager writes the customisation (user, SSH key, Wi-Fi, hostname) to the card. How it handles a local image depends on its version ([rpi-imager v2.1.0, `doc/os_customisation_formats.md`](https://github.com/raspberrypi/rpi-imager/blob/v2.1.0/doc/os_customisation_formats.md)):

- **Imager 2.x** offers no customisation for a plain "Use custom" file, because it cannot tell which format the image expects. Create a local manifest that declares the Bookworm format (`"init_format": "systemd"`) and open it:

  ```
  deploy/image/imager-manifest.sh jaguarconnect-v0.1.0-rc1-arm64.img.xz
  rpi-imager --repo jaguarconnect-v0.1.0-rc1-arm64.rpi-imager-manifest
  ```

  Choose Raspberry Pi Zero 2 W, then the JaguarConnect entry [assumed: the manifest tags the entry `pi3-64bit` but has no `imager.devices` list, so Imager may not offer the device filter; not tried]. If Imager does not show the customisation dialog for it, flash without customisation and use `custom.toml` (below).
- **Imager 1.x** treats every local file as the `systemd` format, which is the correct one for Bookworm, so "Use custom" works directly.

With the `systemd` format Imager writes `firstrun.sh` to the boot partition and adds a `systemd.run=` entry to `cmdline.txt`. The image keeps the stock first-boot hooks this depends on (`init=/usr/lib/raspberrypi-sys-mods/firstboot` in `cmdline.txt`, `userconfig.service`); `deploy/image/inspect-image.sh` checks them.

Settings:

- Hostname: `jaguarconnect` (the image default).
- User: your own username and a strong password, used for `sudo` and the console.
- Services: enable SSH with **public-key authentication** and paste your public key. `/etc/ssh/sshd_config.d/10-jaguarconnect.conf` refuses passwords even if Imager is set to allow them.
- Wi-Fi: the network you will use in the car (phone hotspot or travel router, see [HARDWARE_DAY.md](HARDWARE_DAY.md)) and the Wi-Fi country. Add more networks later with `nmcli`.

### Flash without Imager (headless)

Write the image with any tool, for example:

```
xz -dc jaguarconnect-v0.1.0-rc1-arm64.img.xz | sudo dd of=/dev/sdX bs=4M conv=fsync status=progress
```

Then mount the FAT partition (`bootfs`) and create `custom.toml` in its root. The image's first-boot script applies the file once and deletes it: `/usr/lib/raspberrypi-sys-mods/firstboot` runs `init_config`, which reads the sections below (`raspberrypi-sys-mods` 20250423, read from the base image). On Bookworm this is the only boot-partition file that can install an SSH key and a Wi-Fi network.

```toml
config_version = 1

[system]
hostname = "jaguarconnect"

[user]
name = "<your-username>"
password = "<output of: openssl passwd -6>"
password_encrypted = true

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

The Wi-Fi passphrase sits on the card in clear text until first boot, so keep the card private until then.

The other boot-partition files documented for Bookworm ([Raspberry Pi headless guide, December 2025 revision](https://github.com/raspberrypi/documentation/blob/7b2ec07b505295d3d5c40c6c28024d60f6ad3669/documentation/asciidoc/computers/configuration/headless.adoc)):

- `ssh` (empty): enables SSH. Not enough on this image: without a key, key-only SSH cannot log in.
- `userconf.txt` (`<username>:<encrypted password>`): creates the user. On this image it only helps at the console.
- `wpa_supplicant.conf`: not supported from Bookworm on (same page). Use `[wlan]` in `custom.toml`.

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

Use this on a Pi flashed with the **pinned stock base image** (table above) and set up with Imager or `custom.toml` as in section 1. Do not run `apt full-upgrade` first: the bundle contains what that exact image lacks, and a newer system may need downgrades, which apt refuses.

```
sha256sum -c jaguarconnect-install.tar.gz.sha256                 # on your computer: OK
scp jaguarconnect-install.tar.gz <your-username>@jaguarconnect.local:
ssh <your-username>@jaguarconnect.local
tar -xzf jaguarconnect-install.tar.gz
cd jaguarconnect-install && sha256sum -c --quiet SHA256SUMS      # every file in the bundle
cat MANIFEST                                                     # label, commit, kernel
sudo deploy/install.sh --offline --dry-run
sudo deploy/install.sh --offline
sudo reboot
```

`--offline` installs the bundled `.deb` files with `apt-get install`, apt sources switched off so nothing is downloaded, and holds `linux-image-rpi-v8`, `linux-headers-rpi-v8`, the versioned `6.12.119+rpt-rpi-v8` packages, and the same four for `rpi-2712`. The 2712 kernel package carries the Zero 2 W device tree (`bcm2710-rpi-zero-2-w.dtb`) and `dwc2.dtbo`, and the firmware hook copies the newest kernel's set to `/boot/firmware`, so it must not move either. It installs the prebuilt modules into `/lib/modules/6.12.119+rpt-rpi-v8/updates/jaguarconnect/` and runs `depmod`. The Pi boots the new kernel after the reboot. If `MANIFEST` says `-dev`, the bundle was built from an uncommitted tree.

The holds stop `apt upgrade` from moving the kernel away from the modules. To change the kernel on purpose, release the holds (`--uninstall` does) and use the online installer, or rebuild the bundle for the new kernel.

## 3. Online installer (fallback)

Needs internet access on the Pi (apt and GitHub). The USB data port is switched to peripheral mode, so use Wi-Fi for SSH, not USB networking.

```
sudo apt update && sudo apt full-upgrade && sudo reboot      # DKMS must target the kernel you keep running
git clone <this repo> JaguarConnect && cd JaguarConnect
sudo deploy/install.sh --dry-run                        # prints every step, changes nothing
sudo deploy/install.sh --binary /path/to/jaguarconnect  # arm64 build of the app
sudo reboot
```

Without `--binary` it expects `/usr/local/bin/jaguarconnect` to exist already. If `dist/modules/<running kernel>/` has prebuilt modules, they are used; otherwise DKMS builds them.

| Step | Detail |
|---|---|
| Packages | `bluez`, `bluez-alsa-utils`, `alsa-utils`, `libasound2-plugins`; for DKMS also `dkms`, `git`, `build-essential`, `linux-headers-rpi-v8` |
| Kernel modules | Fetches ipod-gadget at the pinned commit and builds `g_ipod_audio`, `g_ipod_hid`, `g_ipod_gadget` with DKMS |
| Boot | Appends `# added by JaguarConnect`, `[all]`, `dtoverlay=dwc2,dr_mode=peripheral` to `/boot/firmware/config.txt` |
| Bluetooth | `AutoEnable=true`, `DiscoverableTimeout=180`, `PairableTimeout=180`; pairing closed at boot |
| Services | `jaguarconnect-gadget` (restarts on failure), `bluealsa` (A2DP sink only), `bluealsa-aplay-ipod`, `jaguarconnect`, reconnect timer; the stock `bluealsa-aplay` is disabled |
| User | System user `jaguarconnect`, in groups `bluetooth` and `audio`; a udev rule gives it `/dev/iap0` |

### Kernel headers and rebuilds

`linux-headers-rpi-v8` depends on the headers for the current `rpi-v8` kernel, so each kernel upgrade brings matching headers and DKMS rebuilds the modules. Check with `dkms status` (expect `ipod-gadget/ece6b7b ... installed` for the running kernel). Manual rebuild:

```
sudo dkms install --force -m ipod-gadget -v ece6b7b -k "$(uname -r)"
```

`install.sh` exits with "kernel headers for <kernel> not installed; reboot into the new kernel and re-run install.sh" if `/lib/modules/<kernel>/build` is missing, and warns if the running kernel is not a `+rpt-rpi-v8` kernel.

### bluez-alsa

Bookworm packages it as `bluez-alsa-utils`, so no source build is needed. If the package is ever unavailable, build upstream tag `v4.3.1` (commit `f11569451b98a765adf9abc081632bb013f89f57`) from [arkq/bluez-alsa](https://github.com/arkq/bluez-alsa) with `--enable-systemd`; this path is not scripted or tested. The Debian build has no AAC encoder dependency, so expect SBC [assumed: check the codec in `bluealsa-aplay -v` on hardware day].

## 4. Pair the iPhone

Pairing is closed by default. BlueZ 5.66 is pairable only while an agent is registered or `AlwaysPairable` is set; neither is true at boot ([bluez 5.66 `main.conf`](https://github.com/bluez/bluez/blob/5.66/src/main.conf), [`adapter.c`](https://github.com/bluez/bluez/blob/5.66/src/adapter.c)). `main.conf` sets `PairableTimeout = 180` and `DiscoverableTimeout = 180`, so BlueZ closes the window by itself after three minutes even if your SSH session drops.

```
sudo jaguarconnect-pair 120      # at most 180 seconds
```

On the iPhone, open Settings > Bluetooth and select the Pi. When the window ends, the script trusts the paired phone (needed so A2DP connections are accepted without an agent) and runs `sync`, so a power cut right after pairing does not lose the bond. `jaguarconnect-reconnect.timer` asks trusted phones to connect every 30 s; the iPhone normally reconnects by itself.

`deploy/test/run.sh` tests the scripts and the installer modes with stubs. It does not show that pairing works with a real iPhone.

## 5. Hardening checklist

- [ ] SSH: public keys only. The image enforces this; on the other routes set `PasswordAuthentication no`.
- [ ] No default or shared user; your user has a strong password.
- [ ] `ss -ltn` shows only SSH on external addresses. The app's HTTP interface listens on `127.0.0.1:8080`; reach it with `ssh -L 8080:127.0.0.1:8080`.
- [ ] Optional: `sudo apt install nftables` and allow only TCP 22 inbound.
- [ ] Wi-Fi stays on: it is how you reach the Pi in the car. Turning it off (`dtoverlay=disable-wifi`, [overlays README](https://github.com/raspberrypi/linux/blob/rpi-6.12.y/arch/arm/boot/dts/overlays/README)) is an optional later step, once the car works without SSH.
- [ ] No keys, passwords, `custom.toml` or SD images in Git (`.gitignore` covers `.env`, `build/`, `dist/`, `*.img`, `*.img.xz`).

## 6. Traces, rollback, uninstall

Protocol traces: the service runs with `--trace-dir /var/lib/jaguarconnect/traces`. Two limits apply: the app keeps at most 64 MiB of traces in total, newest first, and `systemd-tmpfiles` deletes files older than 14 days. `jaguarconnect-diag` records the trace file names and their total size, not their contents. Traces may contain track titles, so share them deliberately. To copy them off the Pi:

```
scp -r <your-username>@jaguarconnect.local:/var/lib/jaguarconnect/traces ./traces   # as a user that can read them
# or: sudo tar -C /var/lib/jaguarconnect -czf /tmp/traces.tgz traces
```

Rollback: before `install.sh` replaces a different binary or changes a unit file, it saves the current binary and units in `/usr/local/lib/jaguarconnect.prev`. `sudo <deploy>/install.sh --rollback` restores them and restarts `jaguarconnect` and `bluealsa-aplay-ipod`. One previous version is kept. On the image, `<deploy>` is `/opt/jaguarconnect/deploy`.

Uninstall: `sudo <deploy>/install.sh --uninstall` removes the units, scripts, binary, modules (prebuilt and DKMS), the udev, journald and tmpfiles config, and the `config.txt` block it added. It restores what the first install found: a pre-existing `/etc/asound.conf`, and `bluealsa-aplay.service` if it was enabled. It releases the kernel holds. It keeps the traces, the `jaguarconnect` user, installed packages, Bluetooth bonds and the `main.conf` timeouts, and on the image also the hostname and the key-only SSH setting. Reboot afterwards. `--dry-run` works with both options.

## 7. Power and power loss

Power the Pi from **one** source. In the car that is the data port (the micro-USB port nearer the mini-HDMI port), whose 5 V line feeds the Pi's 5 V rail. Do not connect the PWR port at the same time: the two supplies would be wired together. Details and sources: [COMPATIBILITY.md](COMPATIBILITY.md#power).

The root file system stays writable, with logs in RAM (journald `Storage=volatile`), and `cmdline.txt` keeps the stock `fsck.repair=yes`. The read-only overlay file system stays **off** until Bluetooth bond persistence has been checked on hardware: its RAM upper layer would lose `/var/lib/bluetooth`, so the phone would need pairing after every boot. To try it later: `sudo raspi-config` > Performance Options > Overlay File System ([raspi-config source](https://github.com/RPi-Distro/raspi-config/blob/bookworm/raspi-config)), after moving `/var/lib/bluetooth` to a writable partition [assumed: not tested]. Turn the overlay off again before running `apt` or DKMS.
