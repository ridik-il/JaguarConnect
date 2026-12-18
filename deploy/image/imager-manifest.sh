#!/bin/bash
# Write a Raspberry Pi Imager 2.x manifest for a local JaguarConnect image, so Imager offers
# OS customisation for it ("init_format": "systemd", as for official Bookworm images).
# Imager 2.x offers no customisation for a plain "Use custom" file (doc/os_customisation_formats.md).
# Run it on the computer that flashes the card. Open the result with Imager, or use
# rpi-imager --repo FILE.
# Usage: imager-manifest.sh IMAGE.img.xz [OUTPUT.rpi-imager-manifest]
set -euo pipefail

src="$(realpath "${1:?usage: imager-manifest.sh IMAGE.img.xz [OUTPUT]}")"
out="${2:-${src%.img.xz}.rpi-imager-manifest}"
name="$(basename "${src%.img.xz}")"

echo "Reading $name (decompresses once to hash it) ..."
extract_size="$(xz --robot -l "$src" | awk '$1 == "totals" {print $5}')"
extract_sha256="$(xz -dc "$src" | sha256sum | cut -d' ' -f1)"
cat >"$out" <<JSON
{
  "os_list": [
    {
      "name": "JaguarConnect $name",
      "description": "Raspberry Pi OS Lite (Bookworm, 64-bit) with JaguarConnect",
      "icon": "",
      "url": "file://$src",
      "extract_size": $extract_size,
      "extract_sha256": "$extract_sha256",
      "image_download_size": $(stat -c %s "$src"),
      "release_date": "$(date -u -r "$src" +%Y-%m-%d)",
      "init_format": "systemd",
      "devices": ["pi3-64bit"]
    }
  ]
}
JSON
echo "Wrote $out"
