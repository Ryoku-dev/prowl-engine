//go:build darwin || dragonfly || freebsd || linux || netbsd || openbsd

package modelcache

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"sync/atomic"
	"testing"
	"time"
)

func diskFixture(t *testing.T, directory, scope string, allowed func(context.Context) bool, entries int, maxBytes int64) *Disk {
	t.Helper()
	if err := os.Chmod(directory, 0700); err != nil {
		t.Fatal(err)
	}
	d, err := OpenDisk(context.Background(), DiskOptions{Directory: directory, Scope: scope, Key: bytes.Repeat([]byte{7}, 32), Allowed: allowed, MaxEntries: entries, MaxBytes: maxBytes, TTL: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	return d
}
func encryptedRecord(t *testing.T, d *Disk, key Key) []byte {
	t.Helper()
	f, err := d.root.Open(diskName(key))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("unsafe file mode: %v", info.Mode())
	}
	raw, err := io.ReadAll(f)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestDiskEncryptedScopedPolicyAndTamper(t *testing.T) {
	var allowed atomic.Bool
	allowed.Store(true)
	policy := func(context.Context) bool { return allowed.Load() }
	directory := t.TempDir()
	a := diskFixture(t, directory, "owner-a/worktree/session", policy, 2, 4096)
	b := diskFixture(t, directory, "owner-b/worktree/session", policy, 2, 4096)
	key := NewKey("m", "p", "embed", "private prompt")
	value := []byte("sensitive derived embedding fixture")
	a.write(context.Background(), key, value)
	raw := encryptedRecord(t, a, key)
	if bytes.Contains(raw, value) || bytes.Contains(raw, []byte("private prompt")) {
		t.Fatal("plaintext was persisted")
	}
	if got, _, ok := a.read(context.Background(), key); !ok || !bytes.Equal(got, value) {
		t.Fatalf("private record cannot be recovered: %q %v", got, ok)
	}
	if _, _, ok := b.read(context.Background(), key); ok {
		t.Fatal("cross-owner cache read")
	}
	// Even copying a ciphertext with the same caller key cannot cross scope.
	if err := b.root.WriteFile(diskName(key), raw, 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := b.read(context.Background(), key); ok {
		t.Fatal("ciphertext was not bound to owner scope")
	}
	allowed.Store(false)
	if _, _, ok := a.read(context.Background(), key); ok {
		t.Fatal("revoked policy accessed disk")
	}
	if _, err := OpenDisk(context.Background(), DiskOptions{Directory: directory, Scope: "off", Key: bytes.Repeat([]byte{7}, 32), Allowed: policy, MaxEntries: 1, MaxBytes: 100, TTL: time.Minute}); !errors.Is(err, ErrDiskPolicy) {
		t.Fatalf("off policy created a disk tier: %v", err)
	}
	allowed.Store(true)
	raw[len(raw)-1] ^= 1
	if err := a.root.WriteFile(diskName(key), raw, 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := a.read(context.Background(), key); ok {
		t.Fatal("modified ciphertext accepted")
	}
}

func TestDiskEntryBytesTTLAndClearIsolation(t *testing.T) {
	allow := func(context.Context) bool { return true }
	directory := t.TempDir()
	d := diskFixture(t, directory, "a", allow, 1, 100)
	other := diskFixture(t, directory, "b", allow, 1, 100)
	key1, key2 := NewKey("m", "p", "embed", "1"), NewKey("m", "p", "embed", "2")
	d.write(context.Background(), key1, bytes.Repeat([]byte{1}, 30))
	d.write(context.Background(), key2, bytes.Repeat([]byte{2}, 40))
	if _, _, ok := d.read(context.Background(), key1); ok {
		t.Fatal("entry limit did not evict")
	}
	if _, _, ok := d.read(context.Background(), key2); !ok {
		t.Fatal("admitted record missing")
	}
	// Oversized input is not partially written and does not evict the valid record.
	d.write(context.Background(), key1, make([]byte, 101))
	if _, _, ok := d.read(context.Background(), key1); ok {
		t.Fatal("byte admission exceeded")
	}
	if _, _, ok := d.read(context.Background(), key2); !ok {
		t.Fatal("failed admission evicted valid record")
	}
	future := time.Now().Add(2 * time.Minute)
	d.now = func() time.Time { return future }
	if _, _, ok := d.read(context.Background(), key2); ok {
		t.Fatal("expired disk record returned")
	}
	other.write(context.Background(), key1, []byte("other"))
	if err := d.Clear(); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := other.read(context.Background(), key1); !ok {
		t.Fatal("clear crossed scope boundary")
	}
}

func TestDiskRejectsSharedOrSymlinkDirectory(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, 0755); err != nil {
		t.Fatal(err)
	}
	options := DiskOptions{Directory: root, Scope: "a", Key: make([]byte, 32), Allowed: func(context.Context) bool { return true }, MaxEntries: 1, MaxBytes: 100, TTL: time.Minute}
	if d, err := OpenDisk(context.Background(), options); err == nil {
		d.Close()
		t.Fatal("world-readable disk directory accepted")
	}
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	link := root + "-link"
	if err := os.Symlink(root, link); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(link) })
	options.Directory = link
	if d, err := OpenDisk(context.Background(), options); err == nil {
		d.Close()
		t.Fatal("symlink disk directory accepted")
	}
}

func TestCacheRecoversDiskWithoutRecomputationAndClearBarrier(t *testing.T) {
	d := diskFixture(t, t.TempDir(), "private", func(context.Context) bool { return true }, 4, 4096)
	key := NewKey("m", "p", "embed", "x")
	first := New(Config{Disk: d}, byteCodec())
	if _, err := first.Get(context.Background(), key, func(context.Context) ([]byte, error) { return []byte("cached"), nil }); err != nil {
		t.Fatal(err)
	}
	second := New(Config{Disk: d}, byteCodec())
	value, err := second.Get(context.Background(), key, func(context.Context) ([]byte, error) { return nil, errors.New("unexpected recomputation") })
	if err != nil || string(value) != "cached" {
		t.Fatalf("disk tier unavailable: %q %v", value, err)
	}
	if err := second.Clear(); err != nil {
		t.Fatal(err)
	}
	third := New(Config{Disk: d}, byteCodec())
	value, err = third.Get(context.Background(), key, func(context.Context) ([]byte, error) { return []byte("fresh"), nil })
	if err != nil || string(value) != "fresh" {
		t.Fatalf("cleared disk replayed old result: %q %v", value, err)
	}
}

func TestDiskPolicyAlsoInvalidatesMemoryHits(t *testing.T) {
	var allowed atomic.Bool
	allowed.Store(true)
	d := diskFixture(t, t.TempDir(), "policy", func(context.Context) bool { return allowed.Load() }, 2, 4096)
	c := New(Config{Disk: d}, byteCodec())
	key := NewKey("m", "p", "embed", "input")
	_, err := c.Get(context.Background(), key, func(context.Context) ([]byte, error) { return []byte("old"), nil })
	if err != nil {
		t.Fatal(err)
	}
	allowed.Store(false)
	value, err := c.Get(context.Background(), key, func(context.Context) ([]byte, error) { return []byte("new"), nil })
	if err != nil || string(value) != "new" {
		t.Fatalf("revoked disk policy bypassed via memory: %q %v", value, err)
	}
}

func TestDiskByteLimitEvictsIndependentlyOfEntryLimit(t *testing.T) {
	d := diskFixture(t, t.TempDir(), "bytes", func(context.Context) bool { return true }, 4, 100)
	a, b := NewKey("m", "p", "e", "a"), NewKey("m", "p", "e", "b")
	d.write(context.Background(), a, make([]byte, 40))
	d.write(context.Background(), b, make([]byte, 40))
	if _, _, ok := d.read(context.Background(), a); ok {
		t.Fatal("disk bytes grew beyond quota")
	}
	if _, _, ok := d.read(context.Background(), b); !ok {
		t.Fatal("latest admitted record missing")
	}
}

func TestCacheCancellationDoesNotWaitForDiskEncoding(t *testing.T) {
	d := diskFixture(t, t.TempDir(), "cancel", func(context.Context) bool { return true }, 4, 4096)
	started, release := make(chan struct{}), make(chan struct{})
	codec := byteCodec()
	codec.Encode = func(value []byte) ([]byte, error) { close(started); <-release; return value, nil }
	c := New(Config{Disk: d}, codec)
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	key := NewKey("m", "p", "embed", "old")
	go func() {
		_, err := c.Get(ctx, key, func(context.Context) ([]byte, error) { return []byte("old"), nil })
		result <- err
	}()
	<-started
	cancel()
	// The encoder remains blocked: cancellation must not need its mutex.
	err := <-result
	close(release)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("disk encoding blocked cancellation: %v", err)
	}
	if err := c.Clear(); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := d.read(context.Background(), key); ok {
		t.Fatal("canceled encoding repopulated the cleared tier")
	}
}
