# Virtual USB test (dummy_hcd in a QEMU guest)

Loads the ipod-gadget modules next to `dummy_hcd` in a throwaway guest, without a
Raspberry Pi. It tests binding, failed binds, cleanup, descriptors, the HID
transport, and how the sound card side of the audio function survives missed packets.
It does not test the Raspberry Pi kernel, dwc2 or a head unit.

Everything runs in an unprivileged container. Nothing is loaded on the host: its
kernel has no `dummy_hcd`, and there is no `/dev/kvm`, so QEMU emulates the CPU.

```sh
test/usb-virtual/run.sh WORKDIR             # unpatched, then patched
test/usb-virtual/run.sh WORKDIR patched     # one variant
```

`run.sh` builds mainline Linux 6.12.119 (pinned by SHA-256) with KASAN, kmemleak,
lockdep and fault injection, then the pinned ipod-gadget with or without
`deploy/kernel/patches`, and boots it with the container's filesystem as a read-only
root. The kernel build stays in `WORKDIR` and is reused. Logs: `WORKDIR/logs`.

The `unpatched` guest must end in the upstream panic. The `patched` guest must reach
`END` without a `FAIL` line. With both logs present, the descriptors are compared.

| File | Purpose |
|---|---|
| `run.sh` | host-side driver |
| `Dockerfile`, `kernel.config` | build tools, guest userland, kernel options |
| `dummy_hcd-endpoints.patch` | test-only `dummy_hcd` parameters: choose the endpoints on offer, take one isochronous packet per millisecond, fail packets with `-ENODATA` |
| `composite-prepare-failure.patch` | test-only workaround for a mainline crash that would stop the allocation sweep |
| `guest-init.sh`, `guest_test.py` | run in the guest |

`dummy_hcd` has no isochronous transfers. Unmodified, it offers no isochronous
endpoint, so the audio function cannot bind. With `iso_ep=1` the patched UDC offers one
and takes the packets itself; none reaches the emulated host. The missed packets are
injected and say nothing about how often dwc2 misses one. USB audio needs the real
hardware (`HARDWARE_DAY.md`).

`run.sh` applies the two kernel patches when it unpacks the kernel. After changing one,
delete `WORKDIR/src/linux-6.12.119`.

Results: `test/results/usb-virtual.md`.
