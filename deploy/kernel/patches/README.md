# ipod-gadget patches

Patches for https://github.com/oandrew/ipod-gadget at the commit pinned in
`deploy/pins.sh` (`IPOD_GADGET_SHA`).

- 0001 to 0003 make a failed USB function or configuration bind fail cleanly. Upstream
  continues with an incomplete configuration, and the kernel crashes when the host
  selects it.
- 0004 keeps the audio stream alive after missed packets. Upstream goes silent after four.
- 0005 to 0007 fix the start and stop of the audio stream. Upstream can free memory that
  another CPU still uses, and stays silent after a failed start.
- 0008 adds two counters for diagnostics.
- 0009 restarts the audio endpoint when the Pi's USB controller has stopped it after a
  missed frame. Upstream stays silent until the host selects the stream again.
- 0010 also restarts a stream that never completes a packet, and logs the sample rate and
  the first packet.

| Patch | Effect |
|---|---|
| 0001 | `ipod_gadget.c`: return errors from function and configuration registration, release everything acquired |
| 0002 | `ipod_hid.c`: undo partial setup when alloc or bind fails |
| 0003 | `ipod_audio.c`: undo partial setup when bind fails |
| 0004 | `ipod_audio.c`: queue a request again after an error, except when the stream stops. The audio of a missed packet is dropped, as in the kernel's `u_audio.c` |
| 0005 | `ipod_audio.c`: allocate the USB requests in bind and free them in unbind, after `synchronize_rcu()`. Stopping the stream no longer frees a request that a completion on another CPU still uses |
| 0006 | `ipod_audio.c`: undo a failed start and return the error, so that the next alternate setting 1 starts again |
| 0007 | `ipod_audio.c`: hold the PCM stream lock while a completion uses the PCM buffer, so that closing the PCM cannot free it meanwhile |
| 0008 | `ipod_audio.c`: read-only counters `packets_sent` (completed without an error) and `packets_missed` (completed with one) in `/sys/module/g_ipod_audio/parameters/`. Packets cancelled by a stop are in neither |
| 0009 | `ipod_audio.c`: a watchdog every 40 ms. When packets completed since the start and then none for 40 ms, it disables and enables the endpoint, which makes dwc2 (buffer DMA) resynchronise; a stream that never completed a packet is left alone. If the start fails, it tries again every 40 ms. Counter `restarts` in `/sys/module/g_ipod_audio/parameters/`. `audio start` and `audio stop` are logged only when the host selects or leaves the stream |
| 0010 | `ipod_audio.c`: a stream that has completed nothing 1 s after its start or after the host's sample rate request is restarted, then every 1.5 s while nothing completes (counted in `restarts`; the first and every tenth logged). Logs `sample rate N Hz set by the host` and `first packet after N ms, status S`. Also after a stall restart that no packet followed, unlike 0009. It helps only if dwc2 lost the host's IN tokens (unproven). Logs a changed sample rate only. GET_CUR of the sampling frequency returns 44100. Without a running PCM, packets carry silence at the 44.1 kHz cadence (9 x 176, 1 x 180 bytes) instead of repeating the last packet; requests queued at a start are cleared |

Stop jaguarconnect before unloading `g_ipod_gadget`: closing `/dev/iap0` after the unload
uses freed memory in `ipod_hid.c`. These patches do not fix that.

Apply all of them in lexical order at the root of the ipod-gadget checkout:

```sh
for p in deploy/kernel/patches/*.patch; do patch -d ipod-gadget -p1 --fuzz=0 <"$p"; done
```

`deploy/kernel/build-modules.sh` does this, stops if a patch does not apply, and
records each file and its SHA-256 in `BUILDINFO`.

Licence: ipod-gadget is by Andrew Onyshchuk. The repository is MIT-licensed and the
modules declare `MODULE_LICENSE("GPL")`. The patches are offered under the same terms
as the files they change.

Status: not submitted upstream. The patches have no email address and no
`Signed-off-by`; the author has to add both before sending them.

Test evidence: `test/results/usb-virtual.md`.
