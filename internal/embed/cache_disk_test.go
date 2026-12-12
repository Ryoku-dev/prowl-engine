//go:build darwin || dragonfly || freebsd || linux || netbsd || openbsd

package embed

import (
	"bytes"
	"context"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/neur0map/prowl/internal/modelcache"
)

func TestStaticCacheOptionalDiskRecoveryAndClear(t *testing.T) {
	ctx := context.Background()
	disk, err := modelcache.OpenDisk(ctx, modelcache.DiskOptions{Directory: filepath.Join(t.TempDir(), "cache"), Scope: "owner/worktree/session", Key: bytes.Repeat([]byte{9}, 32), Allowed: func(context.Context) bool { return true }, MaxEntries: 8, MaxBytes: 4096, TTL: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	defer disk.Close()
	base := cachedFixture("fixture@sha256")
	first := base.WithCache(modelcache.Config{Disk: disk})
	want, err := first.Embed(ctx, []string{"a b"})
	if err != nil {
		t.Fatal(err)
	}
	second := base.WithCache(modelcache.Config{Disk: disk})
	got, err := second.Embed(ctx, []string{"a b"})
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("disk changed vector bits: %v %v %v", want, got, err)
	}
	if second.CacheStats().TokenEntries != 0 {
		t.Fatal("recovering a persisted vector repeated tokenization")
	}
	if err := second.ClearCaches(); err != nil {
		t.Fatal(err)
	}
	third := base.WithCache(modelcache.Config{Disk: disk})
	got, err = third.Embed(ctx, []string{"a b"})
	if err != nil || !reflect.DeepEqual(got, want) || third.CacheStats().TokenEntries != 1 {
		t.Fatalf("cleared vector was replayed or recomputation changed output: %+v %v", third.CacheStats(), err)
	}
}
