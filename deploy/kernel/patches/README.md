# ipod-gadget patches

Patches for https://github.com/oandrew/ipod-gadget at the commit pinned in
`deploy/pins.sh` (`IPOD_GADGET_SHA`).

- 0001 to 0003 make a failed USB function or configuration bind fail cleanly. Upstream
  continues with an incomplete configuration, and the kernel crashes when the host
  selects it.
- 0004 keeps the audio stream alive after missed packets. Upstream goes silent after four.

| Patch | Effect |
|---|---|
| 0001 | `ipod_gadget.c`: return errors from function and configuration registration, release everything acquired |
| 0002 | `ipod_hid.c`: undo partial setup when alloc or bind fails |
| 0003 | `ipod_audio.c`: undo partial setup when bind fails |
| 0004 | `ipod_audio.c`: queue a request again after an error, except when the stream stops. The audio of a missed packet is dropped, as in the kernel's `u_audio.c` |

Known limitation: `ipod_audio_stop()` frees the USB requests while a completion may still
be running on another CPU. The window is narrow, but a hit could corrupt kernel memory.
Patch 0004 does not fix this. The later fix is to keep the requests allocated until unbind.
Until then, pause the music and switch the car away from the iPod source before restarting
a service or the gadget. Found by reading the code, not reproduced.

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
