#!/usr/bin/env python3
"""Write a Raspberry Pi Imager 2.x manifest for a local JaguarConnect image.

Imager 2.x offers OS customisation (user, SSH key, Wi-Fi) for a local image only through a
manifest that names the format: "init_format": "systemd", as for official Bookworm images
(rpi-imager doc/os_customisation_formats.md). The manifest holds the image's full path, so
run this on the computer that flashes the card, then open the manifest with Imager.
Needs only Python 3.8 or later (macOS: comes with the Xcode command line tools).

Usage: python3 imager-manifest.py IMAGE.img.xz [OUTPUT.rpi-imager-manifest]
"""
import datetime
import hashlib
import json
import lzma
import sys
from pathlib import Path

# The Zero 2 W entry of https://downloads.raspberrypi.com/os_list_imagingutility_v4.json;
# without a device list Imager has no board to choose.
DEVICE_TAG = "pi3-64bit"
DEVICE = {
    "name": "Raspberry Pi Zero 2 W",
    "tags": [DEVICE_TAG],
    "default": True,
    "icon": "",
    "description": "Raspberry Pi Zero 2 W",
    "matching_type": "inclusive",
}


def main():
    if len(sys.argv) not in (2, 3) or not sys.argv[1].endswith(".img.xz"):
        sys.exit(__doc__.rstrip().rsplit("\n", 1)[1])
    image = Path(sys.argv[1]).resolve()
    name = image.name[: -len(".img.xz")]
    out = Path(sys.argv[2]) if len(sys.argv) == 3 else image.with_name(name + ".rpi-imager-manifest")

    print(f"Reading {image.name}: decompressing it once takes a few minutes ...")
    digest, size = hashlib.sha256(), 0
    try:
        with lzma.open(image) as f:
            for chunk in iter(lambda: f.read(1 << 20), b""):
                digest.update(chunk)
                size += len(chunk)
    except (OSError, EOFError, lzma.LZMAError) as e:
        sys.exit(f"error: cannot read {image}: {e}. Copy the image again and check its .sha256.")

    info = image.stat()
    manifest = {
        "imager": {"devices": [DEVICE]},
        "os_list": [
            {
                "name": name,
                "description": "Raspberry Pi OS Lite (Bookworm, 64-bit) with JaguarConnect",
                "icon": "",
                "url": image.as_uri(),
                "extract_size": size,
                "extract_sha256": digest.hexdigest(),
                "image_download_size": info.st_size,
                "release_date": datetime.date.fromtimestamp(info.st_mtime).isoformat(),
                "init_format": "systemd",
                "devices": [DEVICE_TAG],
            }
        ],
    }
    out.write_text(json.dumps(manifest, indent=2) + "\n", encoding="utf-8")
    print(f"Wrote {out}")


if __name__ == "__main__":
    main()
