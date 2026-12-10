//go:build itest

package itest

import (
	"bytes"
	"crypto/rand"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestSmokeReadWrite checks the harness: writes through the mount reach the
// cloud, and cloud files are readable through the mount.
func TestSmokeReadWrite(t *testing.T) {
	cloud := startCloud(t)
	m := startMount(t, cloud, "--vfs-write-back", "0s")

	want := []byte("hello from the mount\n")
	if err := os.WriteFile(filepath.Join(m.Dir, "up.txt"), want, 0o600); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "upload", 30*time.Second, func() bool {
		got, _ := os.ReadFile(filepath.Join(cloud.Dir, "up.txt"))
		return bytes.Equal(got, want)
	})

	want = []byte("hello from the cloud\n")
	if err := os.WriteFile(filepath.Join(cloud.Dir, "down.txt"), want, 0o600); err != nil {
		t.Fatal(err)
	}
	// Refresh the root (an empty "dir" is an error, so pass no dir at all).
	m.RC(t, "vfs/refresh", nil)
	got, err := os.ReadFile(filepath.Join(m.Dir, "down.txt"))
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("mount read = %q, %v; want %q", got, err, want)
	}
}

// TestSniffReadAmplification checks that a small read at the start of an
// uncached file (what GIO does to sniff MIME types) downloads only a small
// range, not the file.
func TestSniffReadAmplification(t *testing.T) {
	const fileSize = 8 << 20
	const limit = 256 << 10

	cloud := startCloud(t)
	data := make([]byte, fileSize)
	_, _ = rand.Read(data)
	if err := os.WriteFile(filepath.Join(cloud.Dir, "big.bin"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	m := startMount(t, cloud)
	if _, err := os.Stat(filepath.Join(m.Dir, "big.bin")); err != nil {
		t.Fatal(err)
	}

	cloud.Proxy.Reset()
	f, err := os.Open(filepath.Join(m.Dir, "big.bin"))
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 4096)
	if _, err := f.ReadAt(buf, 0); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	if !bytes.Equal(buf, data[:4096]) {
		t.Fatal("sniff read returned wrong data")
	}
	// Count any read-ahead the open started: wait until traffic stops.
	got := cloud.Proxy.ResponseBytes()
	for {
		time.Sleep(500 * time.Millisecond)
		now := cloud.Proxy.ResponseBytes()
		if now == got {
			break
		}
		got = now
	}
	t.Logf("4 KiB read of an 8 MiB file transferred %d bytes", got)
	if got > limit {
		t.Errorf("transferred %d bytes for a 4 KiB read, want <= %d", got, limit)
	}
}
