#!/bin/bash -e
# Chroot side: uname -r is the build host's, so name the image's kernel explicitly.
kver="$(basename "$(printf '%s\n' /lib/modules/*+rpt-rpi-v8 | sort -V | tail -n1)")"
/opt/jaguarconnect/deploy/install.sh --kernel "${kver}" --binary /opt/jaguarconnect/jaguarconnect
