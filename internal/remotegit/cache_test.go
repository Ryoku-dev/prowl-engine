package remotegit

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/neur0map/prowl/internal/remotegit/object"
	"github.com/neur0map/prowl/internal/remotegit/pack"
)

func TestIndependentClientsSerializeCacheQuotaAdmission(t *testing.T) {
	testEnvironment(t)
	directory := filepath.Join(t.TempDir(), "domain")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	failures := make(chan error, 4)
	for worker := range 4 {
		cache := &objectCache{dir: directory, max: 80}
		defer cache.close()
		wg.Add(1)
		go func(worker int, cache *objectCache) {
			defer wg.Done()
			var raws []pack.Raw
			for i := range 3 {
				data := []byte(fmt.Sprintf("worker-%d object-%d 0123456789", worker, i))
				raws = append(raws, pack.Raw{OID: object.Hash(object.Blob, data), Type: object.Blob, Data: data})
			}
			failures <- cache.putBatch(ctx, raws)
		}(worker, cache)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		if err != nil {
			t.Fatal(err)
		}
	}
	entries, err := os.ReadDir(directory)
	if err != nil {
		t.Fatal(err)
	}
	var total int64
	for _, entry := range entries {
		st, err := entry.Info()
		if err != nil {
			t.Fatal(err)
		}
		total += st.Size()
		if st.Mode().Perm() != 0600 {
			t.Fatalf("non-private cache file %s: %v", entry.Name(), st.Mode())
		}
	}
	if total > 80 {
		t.Fatalf("concurrent admission exceeded private quota: %d", total)
	}
}
func TestCacheLockSymlinkAndUnrelatedEntriesAreNeverModified(t *testing.T) {
	testEnvironment(t)
	cache := &objectCache{dir: filepath.Join(t.TempDir(), "domain"), max: 1024}
	defer cache.close()
	data := []byte("fixture")
	raw := pack.Raw{OID: object.Hash(object.Blob, data), Type: object.Blob, Data: data}
	if err := cache.putBatch(context.Background(), []pack.Raw{raw}); err != nil {
		t.Fatal(err)
	}
	unrelated := filepath.Join(cache.dir, "keep.txt")
	if err := os.WriteFile(unrelated, []byte("owner content"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := cache.putBatch(context.Background(), []pack.Raw{raw}); !errors.Is(err, ErrCache) {
		t.Fatalf("accepted unknown cache entries: %v", err)
	}
	if body, err := os.ReadFile(unrelated); err != nil || string(body) != "owner content" {
		t.Fatalf("modified unrelated data: %q %v", body, err)
	}
	if err := os.Remove(unrelated); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "target")
	if err := os.WriteFile(target, []byte("do not modify"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(cache.dir, ".lock")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(cache.dir, ".lock")); err != nil {
		t.Fatal(err)
	}
	if err := cache.putBatch(context.Background(), []pack.Raw{raw}); !errors.Is(err, ErrCache) {
		t.Fatalf("followed cache lock symlink: %v", err)
	}
	if body, err := os.ReadFile(target); err != nil || string(body) != "do not modify" {
		t.Fatalf("modified lock target: %q %v", body, err)
	}
}
