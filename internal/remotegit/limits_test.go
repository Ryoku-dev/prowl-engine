package remotegit

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/neur0map/prowl/internal/remotegit/object"
	"github.com/neur0map/prowl/internal/remotegit/pack"
)

func pinFixtureTree(f *gitFixture, entries []object.Entry) {
	var tree bytes.Buffer
	for _, entry := range entries {
		fmt.Fprintf(&tree, "%o %s\x00", entry.Mode, entry.Name)
		tree.Write(entry.OID[:])
	}
	f.tree = object.Hash(object.Tree, tree.Bytes())
	f.objects[f.tree] = pack.Raw{OID: f.tree, Type: object.Tree, Data: tree.Bytes()}
	data := []byte("tree " + f.tree.String() + "\nauthor Fixture <fixture@example.invalid> 1700000002 +0000\ncommitter Fixture <fixture@example.invalid> 1700000002 +0000\n\nlimit fixture\n")
	f.head = object.Hash(object.Commit, data)
	f.objects[f.head] = pack.Raw{OID: f.head, Type: object.Commit, Data: data}
}
func TestHostileTreeNamesNeverEscapeMaterialization(t *testing.T) {
	testEnvironment(t)
	for _, name := range []string{"..", "a/b", ".git", "a\\b", "control\x01"} {
		t.Run(fmt.Sprintf("%x", name), func(t *testing.T) {
			f := newFixture(t)
			pinFixtureTree(f, []object.Entry{{Name: name, Mode: object.ModeFile, OID: f.paths["a.txt"]}})
			server := serveFixture(t, f)
			client := server.client(t, "hostile-tree", Limits{})
			repo, _, err := client.Open(context.Background(), OpenRequest{})
			if err != nil {
				t.Fatal(err)
			}
			got, err := repo.List(context.Background(), ListRequest{})
			if !errors.Is(err, ErrUnsafePath) || got.Coverage.Complete {
				t.Fatalf("accepted tree name %q: %#v %v", name, got, err)
			}
			parent := filepath.Join(t.TempDir(), "scratch")
			materialized, err := repo.Materialize(context.Background(), MaterializeRequest{Full: true, ScratchDir: parent})
			if !errors.Is(err, ErrUnsafePath) || materialized.Directory != "" {
				t.Fatalf("unsafe materialization %#v %v", materialized, err)
			}
			entries, err := os.ReadDir(parent)
			if err != nil || len(entries) != 0 {
				t.Fatalf("left partial scratch: %v %v", entries, err)
			}
		})
	}
}
func TestFileAndOutputLimitsReturnHonestCoverage(t *testing.T) {
	testEnvironment(t)
	f := newFixture(t)
	server := serveFixture(t, f)
	client := server.client(t, "file-limits", Limits{MaxFiles: 2})
	repo, _, err := client.Open(context.Background(), OpenRequest{})
	if err != nil {
		t.Fatal(err)
	}
	listed, err := repo.List(context.Background(), ListRequest{Recursive: true})
	if !errors.Is(err, ErrLimit) || listed.Coverage.Complete || listed.Coverage.Next == "" || len(listed.Entries) != 2 {
		t.Fatalf("file budget %#v %v", listed, err)
	}
	materialized, err := repo.Materialize(context.Background(), MaterializeRequest{Full: true})
	if err != nil {
		t.Fatal(err)
	}
	defer materialized.Cleanup()
	if materialized.Coverage.Complete || materialized.IndexCoverage.Complete || materialized.Materialized != 1 {
		t.Fatalf("incomplete index scope %#v", materialized)
	}
	large := bytes.Repeat([]byte{'x'}, 4096)
	oid := object.Hash(object.Blob, large)
	f.objects[oid] = pack.Raw{OID: oid, Type: object.Blob, Data: large}
	pinFixtureTree(f, []object.Entry{{Name: "large.txt", Mode: object.ModeFile, OID: oid}})
	largeServer := serveFixture(t, f)
	bounded := largeServer.client(t, "output-limit", Limits{MaxOutputBytes: 2048})
	largeRepo, _, err := bounded.Open(context.Background(), OpenRequest{})
	if err != nil {
		t.Fatal(err)
	}
	read, err := largeRepo.Read(context.Background(), "large.txt")
	if err != nil || read.Coverage.Complete || len(read.Blobs) != 0 || read.Cost.BlobBytes != 4096 {
		t.Fatalf("whole-blob output budget %#v %v", read, err)
	}
	if encodedSize(read) > 2048 {
		t.Fatalf("reply exceeded encoded budget: %d", encodedSize(read))
	}
}
func TestAdaptiveBlobBatchesDeduplicateBeforeFetch(t *testing.T) {
	testEnvironment(t)
	f := newFixture(t)
	var entries []object.Entry
	var paths []string
	for i := range 20 {
		name := fmt.Sprintf("f%02d.txt", i)
		data := []byte(fmt.Sprintf("file %02d\n", i))
		oid := object.Hash(object.Blob, data)
		f.objects[oid] = pack.Raw{OID: oid, Type: object.Blob, Data: data}
		entries = append(entries, object.Entry{Name: name, Mode: object.ModeFile, OID: oid})
		paths = append(paths, name, name)
	}
	pinFixtureTree(f, entries)
	server := serveFixture(t, f)
	client := server.client(t, "batches", Limits{})
	repo, _, err := client.Open(context.Background(), OpenRequest{})
	if err != nil {
		t.Fatal(err)
	}
	result, err := repo.ReadBatch(context.Background(), ReadBatchRequest{Paths: paths})
	if err != nil || len(result.Blobs) != 20 || !result.Coverage.Complete {
		t.Fatalf("adaptive read %#v %v", result, err)
	}
	server.mu.Lock()
	defer server.mu.Unlock()
	if server.blobWants != 20 {
		t.Fatalf("fetched %d blobs, wanted 20 unique", server.blobWants)
	}
	sawAdaptive := false
	for _, size := range server.batches {
		if size > 8 {
			t.Fatalf("unbounded first batch %d", size)
		}
		if size == 8 {
			sawAdaptive = true
		}
	}
	if !sawAdaptive {
		t.Fatalf("did not adapt to small objects: %v", server.batches)
	}
}
func TestAuthorizationDomainAndCacheDirectorySymlink(t *testing.T) {
	testEnvironment(t)
	root := t.TempDir()
	first, err := New(Config{URL: "https://example.com/repo.git", AccessScope: "owner", Authorization: "Bearer first", CacheDir: root})
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	second, err := New(Config{URL: "https://example.com/repo.git", AccessScope: "owner", Authorization: "Bearer second", CacheDir: root})
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	if first.scope == second.scope || first.cache.dir == second.cache.dir {
		t.Fatal("authorization credentials shared a cache domain")
	}
	link := filepath.Join(t.TempDir(), "cache-link")
	if err := os.Symlink(t.TempDir(), link); err != nil {
		t.Fatal(err)
	}
	cache := &objectCache{dir: filepath.Join(link, "domain"), max: 1024}
	defer cache.close()
	if _, _, _, err := cache.get(object.OID{}, 1024); !errors.Is(err, ErrCache) {
		t.Fatalf("followed cache directory symlink: %v", err)
	}
}

func TestRepeatedPathsDoNotConsumeTheUniqueFileBudget(t *testing.T) {
	testEnvironment(t)
	server := serveFixture(t, newFixture(t))
	client := server.client(t, "dedup-budget", Limits{MaxFiles: 1})
	repo, _, err := client.Open(context.Background(), OpenRequest{})
	if err != nil {
		t.Fatal(err)
	}
	result, err := repo.ReadBatch(context.Background(), ReadBatchRequest{Paths: []string{"a.txt", "a.txt", "a.txt"}})
	if err != nil || !result.Coverage.Complete || len(result.Blobs) != 1 || result.Coverage.Scanned != 1 {
		t.Fatalf("duplicates consumed admission: %#v %v", result, err)
	}
}

func TestMaterializeObjectBudgetKeepsOnlyItsVerifiedPartialSource(t *testing.T) {
	testEnvironment(t)
	server := serveFixture(t, newFixture(t))
	client := server.client(t, "materialize-budget", Limits{MaxObjects: 2})
	repo, _, err := client.Open(context.Background(), OpenRequest{})
	if err != nil {
		t.Fatal(err)
	}
	result, err := repo.Materialize(context.Background(), MaterializeRequest{Full: true})
	defer result.Cleanup()
	if err != nil || result.Directory == "" || result.Coverage.Complete || result.IndexCoverage.Complete || result.Materialized != 1 || result.Coverage.Reason != "limit-objects" {
		t.Fatalf("lost bounded materialization: %#v %v", result, err)
	}
	body, err := os.ReadFile(filepath.Join(result.Directory, "a.txt"))
	if err != nil || string(body) != "needle one\nneedle two\n" {
		t.Fatalf("lost verified partial file: %q %v", body, err)
	}
	if _, err := os.Stat(filepath.Join(result.Directory, "b.bin")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("wrote an unadmitted blob: %v", err)
	}
}
