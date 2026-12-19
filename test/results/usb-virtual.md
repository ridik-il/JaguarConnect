# Virtual USB test with dummy_hcd: result

Date: 2026-12-18. Not validated on a Raspberry Pi or in a car. This tests the
ipod-gadget modules on mainline x86_64 Linux with `dummy_udc`, not dwc2.

## Verdict

With `deploy/kernel/patches` applied, a failed function or configuration bind leaves
nothing behind: no USB device, no `/dev/iap0`, no sound card, no leak, and no KASAN or
lockdep report. The errors are logged. Without the patches the same test still ends in
the kernel panic. When everything binds, the descriptors are byte-identical with and
without the patches.

The HID path of configuration 2 is now tested for the first time: report descriptor and
one report in each direction.

Patch 0004: the unpatched audio function goes silent for good after four missed packets.
The patched one keeps playing. The misses are injected (`-ENODATA` from a modified
`dummy_hcd`). This shows how the driver reacts to the status, not how dwc2 behaves or how
often it misses a frame. Real isochronous USB audio is not tested and cannot be here.

## Environment

- `test/usb-virtual/run.sh`, unprivileged container, QEMU TCG (no KVM), Debian bookworm userland.
- Linux 6.12.119 from kernel.org (tarball SHA-256 `143b2879…0333`), the mainline base of the target's 6.12.119+rpt, without the Raspberry Pi changes. KASAN, kmemleak, lockdep, sleep-in-atomic checks, failslab and fail_page_alloc are on.
- ipod-gadget `ece6b7b0b29dacb7be0cf9f6436fc390892969e8`, unpatched or with `deploy/kernel/patches`.
- `dummy_hcd` with a test-only patch that chooses the endpoints on offer and, with `iso_ep=1`, takes one isochronous packet per millisecond from the gadget.

`dummy_hcd` has no isochronous transfers ("The emulation does not include
isochronous transfers!"). As shipped it offers no isochronous endpoint, so the audio
function cannot bind. With `iso_ep=1` the function binds and the modified UDC takes its
packets, but none reaches the emulated host. **USB audio streaming cannot be tested
here.** This is a limit of the environment, not evidence about the Pi or dwc2.

```sh
flock <workdir>/heavy.lock test/usb-virtual/run.sh <workdir>/usbvm unpatched patched   # exit 0
```

Logs: `<workdir>/usbvm/logs/{unpatched,patched}.log` (20:46 and 20:54; patched: 88 PASS, 0 FAIL).

## Unpatched: the upstream defect

`ipod_config_bind()` ignores both `usb_add_function()` results and `ipod_bind()`
ignores both `usb_add_config()` results. With no isochronous endpoint:

- `modprobe` exits 0, the UDC shows `g_ipod`, `/dev/iap0` exists, there is no sound card and no error message.
- The host enumerates `05ac:1297`. Configuration 2 holds only the HID function.
- Selecting configuration 2 panics the kernel:

```
Oops: general protection fault, probably for non-canonical address 0xdffffc0000000000: 0000 [#1] SMP KASAN
KASAN: null-ptr-deref in range [0x0000000000000000-0x0000000000000007]
RIP: 0010:composite_setup+0x3800/0x7f10 [libcomposite]
Kernel panic - not syncing: Fatal exception in interrupt
```

- kmemleak reports 38 leaked objects after the loads and unloads before the panic, among them the descriptor copies made while binding.

The first run of this test, on Debian's 6.12.122 and 6.1 kernels, had shown the same panic.

## Patched

Patch SHA-256, the same as in the module `BUILDINFO`:

```
patch: 0001-ipod_gadget-fail-the-bind-when-a-function-or-config-fails.patch 369e9effd3f1540eb149e076daa613cbf3f5af823fc2f374075b296c636b8534
patch: 0002-ipod_hid-undo-partial-setup-when-alloc-or-bind-fails.patch 2156c03f0d4fd95fcca0cadec89cd2ac33c084d3821c31e1a1a6674b5f7563b6
patch: 0003-ipod_audio-undo-partial-setup-when-bind-fails.patch 17d8658e3ae07dc30b35c3b863b5a44a496ed819045f0f41d4bd0d7c6e55d6a4
patch: 0004-ipod_audio-keep-streaming-after-a-missed-packet.patch 52ca9c24369276e5a18719f2f25cee46bfea3ba274c0e5c5d2e76072705251f5
```

| | Test | Result |
|---|---|---|
| a | Audio bind fails (no isochronous endpoint), default and `only_ipod=1`: nothing bound, error logged, no `05ac:1297` device, clean unload; 10 more loads and unloads; then a good bind on the same UDC | PASS |
| b | `disable_audio=1`, with and without `only_ipod=1`: enumerates, configuration 2 selected, hidraw node, 96-byte report descriptor, one HID report each way, disconnect when `/dev/iap0` closes, clean unload | PASS |
| c | Everything bound (`iso_ep=1`), default and `only_ipod=1`: card and `/dev/iap0`, configuration 2 with interfaces audio, audio, HID; HID reports both ways; 10 more loads and unloads | PASS |
| d | HID bind fails after audio was bound (no other IN endpoint, `only_ipod=1`) | PASS |
| d | Mass storage bind fails | PASS |
| d | Allocation sweep: `g_ipod_gadget` loaded 659 times, the nth allocation failing in the nth load. 388 loads bound completely (the kernel tolerated the failure; the last load had none), 136 were refused by the module loader, 135 failed to bind and left nothing | PASS |
| d | After a failed HID bind another gadget (`g_zero`) connects and is configured | PASS |
| | Descriptors identical to unpatched: default, `disable_audio=1`, `only_ipod=1`, `swap_configs=1` | PASS |
| | No BUG, WARNING, KASAN or lockdep report; kmemleak reports nothing at the end | PASS |
| | Missed packets, switching, disconnect and unload while streaming: see the next section | PASS (injected) |
| | Real isochronous USB audio | BLOCKED (`dummy_hcd`) |

The sweep failed at each of these points at least once: getting each instance and each
function, adding each function to its configuration, and the core's own setup.

Negative control: the same audio failure with `usb_remove_function()` taken out of the
error path of `ipod_bind()`. KASAN then reports a use after free on the object allocated
by `fsg_alloc()` and freed in `ipod_bind()`, because the core still unbinds the PTP
configuration afterwards. So the call is needed, and the checks detect such a fault.
Run by hand, not part of `run.sh`; log `uaf.log`.

The sweep needs a workaround in the test kernel (`composite-prepare-failure.patch`).
Mainline 6.12 crashes in `__composite_unbind()` when one of the first allocations in
`composite_dev_prepare()` fails, because `cdev->driver` is not set yet. That is before
ipod-gadget is called, it needs an out-of-memory condition at load time, and it is not
fixed on the Pi.

The test kernel also allows 32 sound cards instead of 8. Mainline `snd_card_init()` keeps
the card slot when it fails. The run before this one (20:40) therefore failed: the sweep used up
all 8 slots, every later audio bind returned `-ENODEV`, and the unload test could not
start. A separate boot confirmed the lost slots. This too needs an out-of-memory
condition, and it is not caused by the gadget patches.

### Missed packets (patch 0004)

`ipod_audio_iso_complete()` does not queue a request again after an error, and the stream
has four requests. In 6.12 dwc2 completes the request of a missed isochronous IN frame with
`-ENODATA` (`drivers/usb/dwc2/gadget.c`). The test UDC does the same on request: one packet
at a time, or a burst completed in one loop. **These misses are injected. How often dwc2
misses a frame, and that its endpoint recovers, is not tested.** The code suggests it does:
its NAK interrupt restarts the endpoint.

`aplay` played noise; "audible" means that the UDC took at least 50 packets that were not
all zero.

| Test | Unpatched | Patched |
|---|---|---|
| Misses one at a time | audible after 3, silent after the 4th; `aplay` ends with `Input/output error`; a new `aplay` stays silent until alternate setting 0, then 1 | 20 misses: audible |
| Burst of 5 | not run | audible |
| Burst of 100 | 4 missed, 96 never queued, silent | audible, same `aplay` still running, pointer 99 packets ahead of the packets taken |
| 2000 in a row | not run | ends; a new `aplay` is audible |
| Log after 2125 misses | not run | 10 lines, no lost request |
| Alternate setting 1, 0, 1 while streaming, 20 times with misses pending and 5 times with a check for sound | not run | audible each time, silent at 0 |
| Port switched off while streaming, then on | not run | device gone and silent, then audible |
| `/dev/iap0` closed while streaming, then unload | not run | clean |
| `g_ipod_gadget` unloaded while streaming | not run | clean; `aplay` ends with `No such device` |

The patched run ends without a KASAN or lockdep report and without a leak.

The audio of a missed packet is dropped and the pointer moves on, as in the kernel's
`u_audio.c`. The pointer thus keeps following the USB clock: one packet per frame, sent or
missed. Sending the data again would delay the stream by 1 ms per miss.

A request can still be lost if `usb_ep_queue()` fails in the completion. In dwc2 that
needs a completion that arrives after the bus was suspended. The driver then logs
`packet request lost`, and the stream recovers when the host selects alternate setting 1
again.

`packet request lost: -108` (`-ESHUTDOWN`) when `/dev/iap0` is closed, as on a service stop,
is harmless: the endpoint is already disabled and the stream is ending.

### Known and not fixed

- Unloading `g_ipod_gadget` while `/dev/iap0` is open frees the HID function, and closing the file afterwards uses freed memory. The unload test keeps the file open to the end for this reason. Stop jaguarconnect before unloading.
- `ipod_audio_stop()` on one CPU can free a request whose completion is running on another. On dwc2, completions and host requests share one interrupt handler. A disconnect started by the gadget side does not. The test UDC serialises them, so it does not test this. Found by reading the code.
- `ipod_hid.c` never cancels `send_work`, so a report queued just before the gadget goes away could be sent too late. Found by reading the code.
- If activating the function fails when `/dev/iap0` is opened, the open count is not taken back. Later opens then succeed without connecting the gadget. Found by reading the code.
- The sound card advertises pause, but its trigger callback returns `-EINVAL` for it.

### What userspace sees after a failed bind

```
g_ipod gadget.0: no isochronous IN endpoint for ipod_audio
g_ipod gadget.0: cannot add function ipod_audio: -19
g_ipod gadget.0: cannot add config 'iPod interface': -19
udc dummy_udc.0: failed to start g_ipod: -19
UDC core: g_ipod: couldn't find an available UDC
```

| | Failed bind | Successful bind |
|---|---|---|
| `modprobe` exit status | 0 | 0 |
| `g_ipod_gadget` in `lsmod` | yes | yes |
| `/sys/class/udc/<udc>/function` | empty | `g_ipod` |
| `/dev/iap0` | absent | present |
| ALSA card `iPodUSB` | absent | present |

`modprobe` succeeds because `usb_gadget_register_driver_owner()` (6.12
`drivers/usb/gadget/udc/core.c`) registers the driver, finds it unbound and returns 0
unless `match_existing_only` is set, which `usb_composite_probe()` does not do. The
same happens when no UDC exists. A check after loading has to read
`/sys/class/udc/*/function`.

### PCM without a host stream

Measured in test c, with configuration 2 selected and the streaming interface in
alternate setting 0: `aplay -D hw:N,0 -f cd /dev/zero` started, the PCM was `RUNNING` with
`hw_ptr 0` and a full buffer (`appl_ptr 16384`), and `aplay` ended after 0.7 s with
`pcm_write: write error: Input/output error`, exit status 1.

Code facts (`ipod_audio.c`, 6.12 `sound/core/pcm_lib.c` and `pcm_native.c`):

- Only `ipod_audio_iso_complete()` advances the pointer, and only while the streaming interface is in alternate setting 1. With patch 0004 a missed packet advances it too; without the patch it does not, and the request is lost.
- Before the host selects alternate setting 1, and after it leaves it, is reset or disconnects, the pointer stands still. The driver does not stop the stream or report an XRUN: the PCM stays `RUNNING`, and the pointer moves again when the host returns to alternate setting 1.
- A blocking write then fills the buffer and waits in `wait_for_avail()` for max(100 ms, 1.1 × buffer duration), at most 408 ms for the 64 KiB maximum buffer, and returns `-EIO` (or the short count, if part of the data was accepted). A non-blocking write returns `-EAGAIN`. `poll()` does not time out by itself. Draining fails with `-EIO` too.

## Not validated

Isochronous audio on a real bus, its timing, missed frames on dwc2, the Raspberry Pi kernel, jaguarconnect on a real `/dev/iap0`, any head unit.
