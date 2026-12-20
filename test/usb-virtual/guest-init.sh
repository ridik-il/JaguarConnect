#!/bin/bash
# PID 1 of the test guest. The root is the container's filesystem, read-only over 9p.
export PATH=/usr/sbin:/usr/bin:/sbin:/bin HOME=/tmp LANG=C.UTF-8
mount -t proc proc /proc
mount -t sysfs sysfs /sys
mount -t devtmpfs dev /dev
mount -t tmpfs tmp /tmp
mount -t tmpfs run /run
mount -t debugfs debug /sys/kernel/debug
variant=$(sed -n 's/.*jc.variant=\([a-z]*\).*/\1/p' /proc/cmdline)
test=$(sed -n 's/.*jc.test=\([a-z]*\).*/\1/p' /proc/cmdline)
mount --bind "/w/modroot-$variant/lib/modules" /lib/modules
uname -a
python3 -I /t/guest_test.py "$variant" "$test"
sync
echo b >/proc/sysrq-trigger
