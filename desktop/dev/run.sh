#!/usr/bin/env bash
# Run a command in the long-lived development container.
#
#   desktop/dev/run.sh go test ./vfs/vfscache/   # runs in the same subdir as $PWD
#   desktop/dev/run.sh shell                     # interactive shell
#   desktop/dev/run.sh stop                      # remove the container
#
# The image is rebuilt when desktop/dev/Containerfile changes. Container
# storage and the Go module/build caches live in $BUILD_TMP (default a dir
# in /tmp) and are shared between runs, so only the first run is slow.
# Commands run as the calling user (keep-id), so file permissions behave as
# on the host. The container gets /dev/fuse so integration tests can mount.
set -euo pipefail

repo="$(cd "$(dirname "$0")/../.." && pwd)"
tmp="${BUILD_TMP:-${TMPDIR:-/tmp}/rclone-desktop-build-$(id -u)}"
mkdir -p "$tmp/root" "$tmp/run" "$tmp/cache/home"
pm=(podman --root "$tmp/root" --runroot "$tmp/run")
name=rclone-desktop-dev
image=localhost/rclone-desktop-dev
containerfile="$repo/desktop/dev/Containerfile"
# Recreate the image and container when this script or the Containerfile changes.
hash="$(cat "$containerfile" "$0" | sha256sum | cut -c1-12)"

ensure_image() {
    if ! "${pm[@]}" image exists "$image:$hash"; then
        echo "run.sh: building dev image $hash" >&2
        "${pm[@]}" build -q -t "$image:$hash" -f "$containerfile" "$repo/desktop/dev" >&2
        "${pm[@]}" rm -f "$name" >/dev/null 2>&1 || true
        "${pm[@]}" images --format '{{.Repository}}:{{.Tag}}' "$image" |
            grep -vx "$image:$hash" | xargs -r "${pm[@]}" rmi -f >/dev/null 2>&1 || true
    fi
}

ensure_container() {
    local running
    running="$("${pm[@]}" inspect -f '{{.State.Running}} {{.ImageName}}' "$name" 2>/dev/null || true)"
    if [ "$running" = "true $image:$hash" ]; then
        return
    fi
    "${pm[@]}" rm -f "$name" >/dev/null 2>&1 || true
    "${pm[@]}" run -d --name "$name" \
        --userns=keep-id -e HOME=/cache/home \
        -v "$repo":/src:Z -v "$tmp/cache":/cache:Z \
        --device /dev/fuse --cap-add SYS_ADMIN \
        -w /src "$image:$hash" sleep infinity >/dev/null
}

case "${1:-}" in
stop)
    "${pm[@]}" rm -f "$name" >/dev/null 2>&1 || true
    exit 0
    ;;
"")
    echo "usage: $0 <command...> | shell | stop" >&2
    exit 2
    ;;
esac

ensure_image
ensure_container

# Run in the container path matching the caller's directory when it is
# inside the repo, otherwise at the repo root.
rel="${PWD#"$repo"}"
[ "$rel" = "$PWD" ] && rel=""
tty=()
[ -t 0 ] && [ -t 1 ] && tty=(-t)

if [ "$1" = shell ]; then
    exec "${pm[@]}" exec -i "${tty[@]}" -w "/src$rel" "$name" bash
fi
exec "${pm[@]}" exec -i "${tty[@]}" -w "/src$rel" "$name" "$@"
