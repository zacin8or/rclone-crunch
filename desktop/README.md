# rclone desktop integration (fork-only)

GNOME desktop integration for `rclone mount`: sync badges in Files, pinning
(*Always Keep on This Device*), *Free Up Space*, a top-bar indicator and a
settings window, for any rclone remote. This directory is fork-only and
never goes into upstream branches.

## Development

There is no Go on the host. Everything builds and runs in a Fedora dev
container managed by `dev/run.sh`. Container storage and the Go caches live
in `/tmp/rclone-desktop-build-$UID`, so only the first run is slow.

| Command | What it does |
|---|---|
| `desktop/build.sh` | Builds a static `desktop/out/rclone-desktop-rclone` |
| `desktop/test.sh [go test args]` | Go unit tests (default `./vfs/... ./cmd/mountlib/...`), `RCLONE_CONFIG=/notfound` |
| `cd desktop && dev/run.sh go test -tags itest ./itest/` | Integration tests (run `desktop/build.sh` first) |
| `desktop/dev/run.sh shell` | Shell in the dev container |
| `desktop/dev/run.sh stop` | Remove the dev container |

`desktop/` is its own Go module, so upstream's `go test ./...` and linters
don't see it.

### Integration tests

`itest/` mounts a throwaway "cloud" inside the dev container: `rclone serve
webdav` over a temp dir, behind a proxy that counts traffic and can inject
latency, HTTP errors or a dropped connection. The mount uses the production
flags (`productionFlags` in `itest/harness_test.go`) and an rc unix socket.
The mounts exist only in the container's mount namespace and never use the
real `rclone.conf` or remotes.

### Inner loop

- Every change: `desktop/test.sh <touched packages>` (about 20 s warm).
- Before a push: the integration tests too (a few seconds).
