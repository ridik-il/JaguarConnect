#!/bin/bash
# Check that versions and pins stated in more than one file agree.
# deploy/pins.sh, deploy/image/common.sh and go.mod are the reference. Usage: .github/scripts/check-versions.sh
set -euo pipefail
# shellcheck source=../../deploy/image/common.sh
. "$(dirname "${BASH_SOURCE[0]}")/../../deploy/image/common.sh"
cd "$repo"
docs=(README.md INSTALLATION.md HARDWARE_DAY.md ARCHITECTURE.md docs/image-build.md)
bad=0

# same WHAT EXPECTED PATTERN FILE...: every match of PATTERN (PCRE) must equal EXPECTED,
# and there must be at least one.
same() {
    local what="$1" want="$2" pattern="$3" found; shift 3
    found="$(grep -oHP -- "$pattern" "$@" || true)"
    if [ -z "$found" ]; then
        echo "FAIL $what: not found in $*"; bad=1
    elif awk -v w="$want" 'substr($0, index($0, ":") + 1) != w { print; n++ } END { exit !n }' <<<"$found"; then
        echo "FAIL $what: the lines above should say $want"; bad=1
    else
        echo "ok   $what: $want"
    fi
}

go="$(sed -n 's/^toolchain go//p' go.mod)"
debian="$(sed -n 's/^DEBIAN_IMAGE=//p' deploy/image/build-in-docker.sh)"
same "Go in the workflows"         "$go" 'go-version: "\K[^"]+' .github/workflows/*.yml
same "Go in README"                "$go" 'toolchain go\K[0-9.]+[0-9]' README.md
same "Debian image in ci.yml"      "$debian" 'debian:\S+' .github/workflows/ci.yml
same "release version in docs"     "$VERSION" 'jaguarconnect-\Kv[0-9]\S*?(?=-arm64)' "${docs[@]}"
same "kernel in docs"              "$KVER" '[0-9.]+\+rpt-rpi-v8' "${docs[@]}"
same "kernel package in docs"      "${KPKG#1:}" '[0-9.]+-[0-9]+\+rpt[0-9]+(?![-\w])' INSTALLATION.md docs/image-build.md
same "base image in docs"          "$BASE_IMG" '20[0-9-]+-raspios[\w-]+\.img\.xz' INSTALLATION.md docs/image-build.md
same "ipod-gadget SHA in docs"     "$IPOD_GADGET_SHA" 'ipod-gadget.{0,60}?\K\b[0-9a-f]{40}\b' INSTALLATION.md docs/image-build.md
exit "$bad"
