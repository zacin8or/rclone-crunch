#!/usr/bin/env bash
# Run Go tests in the dev container with upstream's settings
# (RCLONE_CONFIG=/notfound, so real remotes are never used).
#
#   desktop/test.sh ./vfs/vfscache/            # one package
#   desktop/test.sh -run TestRcPin ./vfs/      # extra go test flags
#   desktop/test.sh                            # the inner-loop default set
set -euo pipefail

repo="$(cd "$(dirname "$0")/.." && pwd)"
cd "$repo"

if [ $# -eq 0 ]; then
    set -- ./vfs/... ./cmd/mountlib/...
fi
exec desktop/dev/run.sh env RCLONE_CONFIG=/notfound go test "$@"
