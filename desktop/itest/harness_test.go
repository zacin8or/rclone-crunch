//go:build itest

// Package itest runs the desktop integration against a real rclone mount.
//
// The "cloud" is `rclone serve webdav` over a temp dir, reached through a
// fault-injecting proxy, and mounted with `rclone mount` under a temp dir.
// Nothing here reads the user's rclone.conf or touches real remotes.
//
// Run in the dev container (it has /dev/fuse):
//
//	desktop/build.sh
//	cd desktop && dev/run.sh go test -tags itest ./itest/
package itest

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// productionFlags are the mount flags the desktop units use.
var productionFlags = []string{
	"--vfs-cache-mode", "full",
	"--dir-cache-time", "1000h",
	"--vfs-read-ahead", "0",
	"--buffer-size", "0",
	"--vfs-read-chunk-size", "128K",
	"--vfs-fast-fingerprint",
}

// rcloneBin returns the rclone binary under test.
func rcloneBin(t *testing.T) string {
	t.Helper()
	bin := os.Getenv("RCLONE_BIN")
	if bin == "" {
		bin = "../out/rclone-desktop-rclone"
	}
	abs, err := filepath.Abs(bin)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(abs); err != nil {
		t.Fatalf("rclone binary not found (run desktop/build.sh or set RCLONE_BIN): %v", err)
	}
	return abs
}

// startProc starts a long-running rclone and stops it at cleanup.
func startProc(t *testing.T, name string, args ...string) *exec.Cmd {
	t.Helper()
	cmd := exec.Command(rcloneBin(t), args...)
	cmd.Env = append(os.Environ(), "RCLONE_CONFIG=/notfound")
	logPath := filepath.Join(t.TempDir(), name+".log")
	logFile, err := os.Create(logPath)
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	t.Cleanup(func() {
		_ = cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			_ = cmd.Process.Kill()
			<-done
		}
		_ = logFile.Close()
		if t.Failed() || testing.Verbose() {
			if b, err := os.ReadFile(logPath); err == nil {
				t.Logf("--- %s log ---\n%s", name, tail(b, 60))
			}
		}
	})
	return cmd
}

func tail(b []byte, lines int) string {
	parts := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
	if len(parts) > lines {
		parts = parts[len(parts)-lines:]
	}
	return strings.Join(parts, "\n")
}

func freeAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	_ = l.Close()
	return addr
}

func waitFor(t *testing.T, what string, timeout time.Duration, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out after %v waiting for %s", timeout, what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// Cloud is a webdav server over a local dir, behind a FaultProxy.
type Cloud struct {
	Dir   string      // files as the cloud stores them
	Proxy *FaultProxy // what the mount talks to
}

// startCloud serves a fresh temp dir over webdav behind a fault proxy.
func startCloud(t *testing.T) *Cloud {
	t.Helper()
	dir := t.TempDir()
	addr := freeAddr(t)
	// The cloud must show changes to dir at once, so no dir cache.
	startProc(t, "webdav", "serve", "webdav", dir, "--addr", addr, "--dir-cache-time", "0s")
	waitFor(t, "webdav server", 10*time.Second, func() bool {
		c, err := net.Dial("tcp", addr)
		if err == nil {
			_ = c.Close()
		}
		return err == nil
	})
	return &Cloud{Dir: dir, Proxy: startFaultProxy(t, "http://"+addr)}
}

// FaultProxy is a reverse proxy that counts traffic and injects faults.
type FaultProxy struct {
	URL       string
	respBytes atomic.Int64 // body bytes sent back to the client
	requests  atomic.Int64
	offline   atomic.Bool  // drop every connection
	failNext  atomic.Int64 // answer this many requests with failStatus
	failCode  atomic.Int64
	latency   atomic.Int64 // added per request, in ns
}

func startFaultProxy(t *testing.T, target string) *FaultProxy {
	t.Helper()
	u, err := url.Parse(target)
	if err != nil {
		t.Fatal(err)
	}
	p := &FaultProxy{}
	rp := httputil.NewSingleHostReverseProxy(u)
	rp.ModifyResponse = func(r *http.Response) error {
		r.Body = &countingBody{ReadCloser: r.Body, n: &p.respBytes}
		return nil
	}
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.requests.Add(1)
		if d := p.latency.Load(); d > 0 {
			time.Sleep(time.Duration(d))
		}
		if p.offline.Load() {
			if hj, ok := w.(http.Hijacker); ok {
				if c, _, err := hj.Hijack(); err == nil {
					_ = c.Close()
					return
				}
			}
			http.Error(w, "offline", http.StatusServiceUnavailable)
			return
		}
		if p.failNext.Load() > 0 && p.failNext.Add(-1) >= 0 {
			w.Header().Set("Retry-After", "1")
			http.Error(w, "injected", int(p.failCode.Load()))
			return
		}
		rp.ServeHTTP(w, r)
	})
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: h}
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() { _ = srv.Close() })
	p.URL = "http://" + l.Addr().String()
	return p
}

// ResponseBytes returns the body bytes served since the last Reset.
func (p *FaultProxy) ResponseBytes() int64 { return p.respBytes.Load() }

// Reset zeroes the traffic counters.
func (p *FaultProxy) Reset() { p.respBytes.Store(0); p.requests.Store(0) }

// SetOffline drops all connections while on.
func (p *FaultProxy) SetOffline(on bool) { p.offline.Store(on) }

// FailNext answers the next n requests with HTTP status code.
func (p *FaultProxy) FailNext(n int, code int) {
	p.failCode.Store(int64(code))
	p.failNext.Store(int64(n))
}

type countingBody struct {
	io.ReadCloser
	n *atomic.Int64
}

func (c *countingBody) Read(b []byte) (int, error) {
	n, err := c.ReadCloser.Read(b)
	c.n.Add(int64(n))
	return n, err
}

// Mount is a running `rclone mount` with an rc unix socket.
type Mount struct {
	Dir      string
	CacheDir string
	Socket   string
	rc       *http.Client
}

// startMount mounts the cloud under a temp dir with productionFlags plus extra.
func startMount(t *testing.T, cloud *Cloud, extra ...string) *Mount {
	t.Helper()
	base := t.TempDir()
	m := &Mount{
		Dir:      filepath.Join(base, "mnt"),
		CacheDir: filepath.Join(base, "cache"),
		Socket:   filepath.Join(base, "rc.sock"),
	}
	if err := os.Mkdir(m.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	remote := fmt.Sprintf(":webdav,url=%q:", cloud.Proxy.URL)
	args := append([]string{"mount", remote, m.Dir,
		"--cache-dir", m.CacheDir,
		"--rc", "--rc-addr", "unix://" + m.Socket, "--rc-no-auth",
		"-v",
	}, productionFlags...)
	args = append(args, extra...)
	startProc(t, "mount", args...)
	m.rc = &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", m.Socket)
		},
	}}
	waitFor(t, "mount", 15*time.Second, func() bool { return isMounted(m.Dir) })
	t.Cleanup(func() {
		// rclone unmounts on SIGTERM (startProc cleanup runs after this);
		// this is the fallback if it died without unmounting.
		if isMounted(m.Dir) {
			_ = exec.Command("fusermount3", "-u", "-z", m.Dir).Run()
		}
	})
	return m
}

func isMounted(dir string) bool {
	f, err := os.Open("/proc/self/mountinfo")
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	s := bufio.NewScanner(f)
	for s.Scan() {
		fields := strings.Fields(s.Text())
		if len(fields) > 4 && fields[4] == dir {
			return true
		}
	}
	return false
}

// RC calls an rc method on the mount and decodes the JSON reply.
func (m *Mount) RC(t *testing.T, method string, in map[string]any) map[string]any {
	t.Helper()
	if in == nil {
		in = map[string]any{}
	}
	body, _ := json.Marshal(in)
	resp, err := m.rc.Post("http://rc/"+method, "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("rc %s: %v", method, err)
	}
	defer func() { _ = resp.Body.Close() }()
	var out map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("rc %s: decode: %v", method, err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("rc %s: HTTP %d: %v", method, resp.StatusCode, out)
	}
	return out
}
