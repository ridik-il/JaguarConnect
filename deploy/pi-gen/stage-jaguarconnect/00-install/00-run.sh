#!/bin/bash -e
# Host side: copy the deploy tree and the prebuilt arm64 binary into the image.
install -d "${ROOTFS_DIR}/opt/jaguarconnect"
cp -r "${JAGUARCONNECT_DIR}/deploy" "${ROOTFS_DIR}/opt/jaguarconnect/"
install -m 0755 "${JAGUARCONNECT_BIN}" "${ROOTFS_DIR}/opt/jaguarconnect/jaguarconnect"
