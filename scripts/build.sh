#!/usr/bin/env bash
# Build instrumenta into the file OUT. install.sh and platform.json both use it.
#
#   scripts/build.sh OUT      GO=<path to go>, GOOS and GOARCH are honoured
set -euo pipefail

repo="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
[ $# -eq 1 ] || { echo "usage: scripts/build.sh OUT" >&2; exit 2; }
mkdir -p "$(dirname "$1")"
out="$(cd "$(dirname "$1")" && pwd)/$(basename "$1")"

version="$(git -C "$repo" describe --tags --always --dirty 2>/dev/null || echo dev)"
cd "$repo"
CGO_ENABLED=0 "${GO:-go}" build -trimpath -ldflags "-s -w -X main.version=$version" -o "$out" ./cmd/instrumenta
chmod 755 "$out"
