#!/usr/bin/env bash
# Build the desktop integration binaries in the dev container (no Go needed
# on the host).
#
#   desktop/build.sh   -> desktop/out/rclone-desktop-rclone
#
# The binaries are static, so they run on the host.
set -euo pipefail

repo="$(cd "$(dirname "$0")/.." && pwd)"
cd "$repo"
mkdir -p desktop/out

version="$(git describe --tags --always --dirty 2>/dev/null || echo dev)-desktop"
desktop/dev/run.sh env CGO_ENABLED=0 go build -trimpath \
    -ldflags "-s -X github.com/rclone/rclone/fs.Version=$version" \
    -o desktop/out/rclone-desktop-rclone .

echo "Built: $repo/desktop/out/rclone-desktop-rclone ($version)"
