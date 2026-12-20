# ARM64 emulation and kernel-module build results

Date: 2026-12-17/18. Host: Ubuntu 24.04 VM, kernel 7.0.0-44-generic, x86_64, 4 CPUs,
no KVM, no binfmt_misc entry for aarch64, unprivileged user namespaces blocked.
Everything below ran as the normal user: no sudo, no privileged container.
Scratch lives in `~/jc-work` (outside the repo).

## Tools

| Tool | Version | Source and check |
|---|---|---|
| qemu-aarch64-static | 1:8.2.2+ds-0ubuntu1.20 | `qemu-user-static` .deb from archive.ubuntu.com. Its SHA256 `e94a0792…dcb2` matches `noble-updates/universe/binary-amd64/Packages.gz`, whose hash matches `noble-updates/InRelease`, verified with `gpgv` against `ubuntu-archive-keyring.gpg`. The planned 1:8.2.2+ds-0ubuntu1.18 has been removed from the mirror (404). |
| proot | 5.1.0-1.3 | `apt download proot` (apt checks the hash against the signed index). SHA256 `01a5d27c…bbb`. |
| arm64 rootfs | Debian 12.15 | `debian:bookworm@sha256:4184f9eb21de4caff3f5437c44cabdd00732da98610ea65135159cba2d9d31dc` (linux/arm64/v8 manifest of index `sha256:1d04200c…3e75`, created 2026-11-23). Extracted with `docker pull --platform linux/arm64`, `docker create`, `docker export \| tar -x`. Never run with `docker run`. |
| Go | go1.26.12 (go.mod toolchain) | |

```sh
apt download proot                          # qemu: curl from the pool, then verify as above
dpkg-deb -x proot_5.1.0-1.3_amd64.deb ~/jc-work/tools
dpkg-deb --fsys-tarfile qemu-user-static_8.2.2+ds-0ubuntu1.20_amd64.deb \
  | tar -x -C ~/jc-work/tools ./usr/bin/qemu-aarch64-static
D=sha256:4184f9eb21de4caff3f5437c44cabdd00732da98610ea65135159cba2d9d31dc
docker pull --platform linux/arm64 debian:bookworm@$D
C=$(docker create --platform linux/arm64 debian:bookworm@$D)
docker export $C | tar -x -C ~/jc-work/arm64/rootfs --exclude='dev/*'
```

### Two proot problems and the workarounds

1. **proot 5.1.0 does not translate `statx` or `faccessat2`.** qemu-user forwards the guest's calls to these host syscalls, so they resolved against the host filesystem: `ls -l` in the rootfs showed the host's `/usr/share/doc` (1741 entries), and apt failed with `NO_PUBKEY` because gpgv could not open the rootfs keyring. Fix: run proot under a user-level seccomp filter that makes those two syscalls return ENOSYS. glibc and qemu then fall back to `newfstatat`/`faccessat`, which proot does translate. This needs no privilege (`systemd-run --user`). Building proot 5.4.0 from source was the other option; auto mode blocked it, so it was not used.
2. **godbus under fake root.** With `proot -0`, `getuid()` returns 0 and godbus sends that uid in `SCM_CREDENTIALS`. The kernel rejects it: `fatal: simulator: write unix @: sendmsg: operation not permitted`. The simulator therefore runs without `-0` (`INROOT_USER=1`). The rootfs also needs a passwd entry for uid 1000 (`useradd -u 1000 jc`), or Bookworm's dbus-daemon exits with `Could not get password database information for UID of current process` and the client sees `recvmsg: connection reset by peer`.

Wrapper used for every rootfs command (`~/jc-work/tools/inroot`):

```sh
ROOT=-0; [ "${INROOT_USER:-0}" = 1 ] && ROOT=
T=$HOME/jc-work/tools/usr/bin
exec systemd-run --user --quiet --wait --pipe --collect \
  -p 'SystemCallFilter=~statx faccessat2' -p SystemCallErrorNumber=ENOSYS \
  /usr/bin/env -i PATH=/usr/sbin:/usr/bin:/sbin:/bin HOME=/root TERM=dumb LANG=C.UTF-8 PROOT_NO_SECCOMP=1 \
  "$T/proot" $ROOT -q "$T/qemu-aarch64-static" -r $HOME/jc-work/arm64/rootfs \
  -b /dev -b /proc -b /sys -b /etc/resolv.conf -b $HOME/jc-work/arm64/share:/share \
  ${INROOT_BIND:+-b "$INROOT_BIND"} -w / "$@"
```

apt in the rootfs needs `APT::Sandbox::User "root";` (`/etc/apt/apt.conf.d/99proot`).

## A. ARM64 execution

### Binary

`make build-arm64` gave `dist/jaguarconnect-linux-arm64`: ELF 64-bit LSB executable, ARM aarch64, statically linked, stripped, **8,061,090 bytes**. Version `721626d-dirty`, SHA256 `fe9c72a6f9ad2ebf64cbf2979796cf67e0a84502a38b03e8296a1b11d55f7d23`. The working tree was dirty (staged, uncommitted). While this work ran, another process rebuilt `dist/` from commit 0af4061 (still `-dirty`): SHA256 `589fdc9d8fb903394a0e4a6bba9d6d12598b28c98043bf4b8d51f5121f2ec810`. That binary was smoke-tested again below.

At the time of this run there was no `--version` flag (exit status 2). The flag has since been added: `jaguarconnect --version` prints the module version and VCS stamp and exits 0; see TEST_RESULTS.md.

### Direct qemu-user run (host dbus-daemon)

```sh
Q=~/jc-work/tools/usr/bin/qemu-aarch64-static
$Q dist/jaguarconnect-linux-arm64 --sim --http 127.0.0.1:18080
```

Without binfmt, qemu-user does not take over `execve`. The `dbus-daemon` child is therefore the host's native x86_64 binary: an arm64 Go process talking D-Bus to an x86 daemon.

| Request | fe9c72a6 (721626d) | 589fdc9d (0af4061) |
|---|---|---|
| `GET /` | 200, 4492 B | 200, 4693 B |
| `GET /api/state` | 200 | 200, 1760 B |
| `POST /api/debug/next` | 204 | 204 |
| `POST /api/headunit/next` | 204 | 204 |
| `POST /api/headunit/pause` | 204 | 204 |
| VmHWM (qemu process, approx. RSS) | 29,764 kB | 30,200 kB |

Log (fe9c72a6): `iAP communication established`, `head unit identified (lingoes 0x415)`, `head unit entered extended mode`, `play status notifications mask 0xd`, fake-BlueZ track changes, `steering wheel next -> PlayControl 0x03`, `pause -> PlayControl 0x0b`. SIGINT gave a clean stop (`bluez: no media player`).

RSS under qemu includes the emulator and its translation cache. It is an upper bound, not the Pi's figure.

### proot Bookworm rootfs run (Bookworm dbus-daemon 1.14.10-1~deb12u2)

```sh
inroot apt-get install -y --no-install-recommends dbus-daemon curl ca-certificates gnupg
inroot useradd -u 1000 -m -s /bin/sh jc
INROOT_USER=1 inroot /share/simtest.sh      # starts --sim on :18081, curls, SIGINT
```

Binary fe9c72a6. Result:

```
ready after 1s
GET / -> 200 4492B
POST /api/debug/next -> 204
POST /api/headunit/next -> 204
POST /api/headunit/pause -> 204
POST /api/headunit/bogus -> 404
GET /api/state -> 2323B
dbus-daemon	1.14.10-1~deb12u2
VmHWM:	   32404 kB
exit=0
```

`/api/state` after the commands: track "Happy 😀🎶", player `paused`, head unit `paused`, `extendedMode: true`, 16 events. The private bus works in both directions: fake BlueZ is served over the Bookworm dbus-daemon and the bluez client follows its player, and head-unit commands come back through iAP to BlueZ. The rootfs PATH contains only arm64 binaries, and the passwd failure above came from the rootfs dbus-daemon, so the daemon was the arm64 Bookworm build.

### Test suite as arm64

```sh
GOARCH=arm64 CGO_ENABLED=0 go test -count=1 -v -exec ~/jc-work/tools/usr/bin/qemu-aarch64-static ./...
```

Current result, 2026-12-18: **136 PASS, 0 FAIL, 0 SKIP.** History: on 2026-12-18 the tree then current gave 121 PASS, 0 FAIL, 0 SKIP. At commit 0af4061 (dirty tree) it was 118 PASS: every package `ok` (bluez 2.9 s, iap 2.4 s, player 0.1 s, sim 9.2 s, usblink 0.2 s, web 0.1 s). The D-Bus tests ran against the host dbus-daemon (see above). The earlier 721626d tree gave 116 PASS. Wall time about 22 s.

`-race` does not work here. The race detector needs cgo, and cgo needs an aarch64 C cross-compiler, which this VM does not have: `gcc_arm64.S:71: Error: no such instruction: 'ldp x19,x20,[sp,'`. This is a build failure, not a test failure. Run `make race` on the Pi or on a native arm64 runner.

## B. ipod-gadget kernel modules

| Item | Value |
|---|---|
| Kernel | 6.12.119+rpt-rpi-v8 |
| Headers | linux-headers-rpi-v8 1:6.12.119-1+rpt1 → linux-headers-6.12.119+rpt-rpi-v8, -common-rpi, linux-kbuild-6.12.119+rpt (same version) |
| Archive key | `CF8A1AF502A2AA2D763BAE7E82B129927FA3303E` "Raspberry Pi Archive Signing Key". The same fingerprint is in https://archive.raspberrypi.com/debian/raspberrypi.gpg.key and in RPi-Distro/pi-gen `bookworm:stage0/files/raspberrypi.gpg`. |
| Kernel compiler | headers `.config`: `CONFIG_CC_VERSION_TEXT="aarch64-linux-gnu-gcc-12 (Debian 12.2.0-14+deb12u1) 12.2.0"` |
| Compiler used | gcc-12 12.2.0-14+deb12u1 from Bookworm: an exact match |
| ipod-gadget | ece6b7b0b29dacb7be0cf9f6436fc390892969e8 (2025-08-14, "Use hid_descriptor.rpt_desc on >= 6.12.34"), MIT; modules declare `MODULE_LICENSE("GPL")` |
| Patches | eight, in `deploy/kernel/patches/`, applied with `patch -p1 --fuzz=0`. 0001 to 0003 make a failed USB bind fail cleanly, 0004 keeps the audio stream alive after missed packets, 0005 to 0007 fix starting and stopping it, 0008 adds packet counters; see `test/results/usb-virtual.md`. The patched source compiles on 6.12.119 with no warnings. |

```sh
INROOT_BIND=$HOME/JaguarConnect:/src inroot /src/deploy/kernel/build-modules.sh
```

The script installs only the toolchain with apt. It downloads the exact header, kbuild and image packages with `apt-get download` (hash-checked against the signed index) and unpacks them with `dpkg-deb -x` into a temporary directory. It never installs headers or a kernel. The first attempt used `dpkg -i --ignore-depends=linux-image-…`, which left apt with unmet dependencies; those packages were then removed from the rootfs with `dpkg -r`, and `apt-get check` is clean. The only absolute path in the headers (`include /usr/src/linux-headers-…-common-rpi/Makefile`) is rewritten to the unpacked copy.

### Validation

Reference vermagic comes from `lib/modules/6.12.119+rpt-rpi-v8/kernel/drivers/usb/gadget/libcomposite.ko.xz`, taken from linux-image-6.12.119+rpt-rpi-v8 1:6.12.119-1+rpt1 (unpacked, not installed):
`6.12.119+rpt-rpi-v8 SMP preempt mod_unload modversions aarch64`.

| Module | `file` | vermagic | depends | undefined syms | owners |
|---|---|---|---|---|---|
| g_ipod_audio.ko | ELF 64-bit LSB relocatable, ARM aarch64 | = reference | snd-pcm,snd,libcomposite | 47 | vmlinux, snd-pcm, snd, libcomposite |
| g_ipod_hid.ko | ELF 64-bit LSB relocatable, ARM aarch64 | = reference | libcomposite | 59 | vmlinux, libcomposite |
| g_ipod_gadget.ko | ELF 64-bit LSB relocatable, ARM aarch64 | = reference | libcomposite | 14 | vmlinux, libcomposite |

Symbol check: every `nm -u` symbol is in the headers' `Module.symvers`. Its owner is `vmlinux` or a module named in `depends`. Across all three modules the unique symbols are 62 from vmlinux, 19 from libcomposite, 10 from snd-pcm and 3 from snd. The modules export nothing to each other (their own Module.symvers is empty). Negative checks of the same awk program:
removing `snd-pcm` from depends fails with `snd_pcm_hw_constraint_integer from snd_pcm not in depends` (rc 1), and an injected `not_a_kernel_symbol` fails with `unexported: not_a_kernel_symbol` (rc 1).

The image package ships `libcomposite.ko.xz` and `function/usb_f_mass_storage.ko.xz`. Its config has `CONFIG_USB_LIBCOMPOSITE=m`, `CONFIG_USB_F_MASS_STORAGE=m` and `CONFIG_USB_CONFIGFS=m`. `usb_f_mass_storage` is not in `depends` because the gadget requests it by name at runtime. It must be present, and it is.

### Reproducibility

Without a prefix map, `g_ipod_hid.ko` embedded the random work path (`/tmp/tmp.XXXX/ipod-gadget/gadget/ipod_hid.c`, from `__FILE__`) and changed hash on every run. The script therefore passes `KCFLAGS=-ffile-prefix-map=$src/=`.

Patched modules, built twice in full on 2026-12-19. The two output directories, `BUILDINFO` included, are identical (`diff -r`), and the build logs contain no warning:

```
6878eadef6ba53a2ec4c2089d438e097abfd8e7f9e9c8bfd8e9ab272315ae844  g_ipod_audio.ko
02264cda31b9945589bd3e5d1617f19fc3ea74b840c78c57914d49052733a522  g_ipod_hid.ko
f2898e1d3a785bfac67ae0b096add254319a902ed9567bb04422273b578c57a2  g_ipod_gadget.ko
```

The patches are recorded in `BUILDINFO`, one line each:

```
patch: 0001-ipod_gadget-fail-the-bind-when-a-function-or-config-fails.patch 369e9effd3f1540eb149e076daa613cbf3f5af823fc2f374075b296c636b8534
patch: 0002-ipod_hid-undo-partial-setup-when-alloc-or-bind-fails.patch 2156c03f0d4fd95fcca0cadec89cd2ac33c084d3821c31e1a1a6674b5f7563b6
patch: 0003-ipod_audio-undo-partial-setup-when-bind-fails.patch 17d8658e3ae07dc30b35c3b863b5a44a496ed819045f0f41d4bd0d7c6e55d6a4
patch: 0004-ipod_audio-keep-streaming-after-a-missed-packet.patch 52ca9c24369276e5a18719f2f25cee46bfea3ba274c0e5c5d2e76072705251f5
patch: 0005-ipod_audio-do-not-free-a-request-that-a-completion-still-uses.patch a133f32b995de2c248912b3388797a805f5a17ca7fda0bed431c8300ed8ea948
patch: 0006-ipod_audio-undo-a-failed-start.patch a67e1f0fb0ce50445a9584161c91036d8fd65ffc34d9d4f5cc35af0bcdd7f482
patch: 0007-ipod_audio-hold-the-PCM-stream-lock-while-copying-audio.patch cbc74335f87603cd65d1b96e5eb67b8710c5a9323fe236cf019b00b96b4cd5c4
patch: 0008-ipod_audio-count-sent-and-missed-packets.patch 2b3358cc66782766787fec2ae18d51342f70cdd79438269ccc25ae17c963ced4
```

The unpatched modules of 2026-12-17 had the hashes `7ce3e5ad…8b4e` (audio), `5f9eedb4…6196` (hid) and `6b1cf1db…9941` (gadget). An audio module with the hash `98b89899…c183` has patches 0001 to 0003 only, one with `f53f1b96…3074` has 0001 to 0004. Images and bundles built from any of those need a rebuild.

Two of the four attempts on 2026-12-19 stopped with `Error 127` and no message, each in a different make recipe: proot or qemu failed to start a command. The script then exits without touching `dist/modules`. The same inputs built when it was run again.

A full script run takes about 3–4 minutes under proot and qemu. The compile itself is about 1.5 minutes.

`shellcheck` 0.11.0 reports no findings for `deploy/kernel/build-modules.sh`.

## Notes for other owners

- **Installer (`deploy/install.sh`)** builds with DKMS against `/lib/modules/$(uname -r)/build`. It installs the unpinned `linux-headers-rpi-v8`, so headers can drift from the running kernel, or arrive before the matching kernel is booted. To ship the prebuilt modules instead: install `linux-image-6.12.119+rpt-rpi-v8=1:6.12.119-1+rpt1`, `apt-mark hold` the image and header packages (see BUILDINFO), copy `dist/modules/6.12.119+rpt-rpi-v8/*.ko` to `/lib/modules/6.12.119+rpt-rpi-v8/updates/`, and run `depmod`. DKMS, build-essential and the headers are then not needed on the Pi.
- **Rootfs reuse:** `~/jc-work/arm64/rootfs` has the Raspberry Pi archive configured (`/etc/apt/sources.list.d/raspi.sources`, key in `/etc/apt/keyrings/`). From the RPi archive it pulled libc6 2.36-9+rpt2+deb12u15 and linux-libc-dev 1:6.12.119-1+rpt1. `apt-get download` works for arm64 .debs through the `inroot` wrapper.
