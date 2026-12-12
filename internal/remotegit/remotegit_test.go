package remotegit

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neur0map/prowl/internal/remotegit/object"
	"github.com/neur0map/prowl/internal/remotegit/pack"
)

func TestNativeHTTPSLazySnapshotAndAllOperations(t *testing.T) {
	testEnvironment(t)
	fixture := newFixture(t)
	server := serveFixture(t, fixture)
	client := server.client(t, "owner:alice/session:one", Limits{})
	repo, opened, err := client.Open(context.Background(), OpenRequest{Ref: "main"})
	if err != nil {
		t.Fatal(err)
	}
	if opened.Snapshot.Commit != fixture.head.String() || opened.Snapshot.RootTree != fixture.tree.String() || !opened.Coverage.Complete {
		t.Fatalf("wrong snapshot: %#v", opened)
	}
	listed, err := repo.List(context.Background(), ListRequest{Recursive: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(listed.Entries) != 7 || !listed.Coverage.Complete {
		t.Fatalf("list: %#v", listed)
	}
	server.mu.Lock()
	downloaded := server.blobWants
	server.mu.Unlock()
	if downloaded != 0 {
		t.Fatal("Open/List implicitly downloaded blobs")
	}
	found, err := repo.Find(context.Background(), FindRequest{Pattern: "*.go"})
	if err != nil || len(found.Entries) != 1 || found.Entries[0].Path != "src/main.go" {
		t.Fatalf("find: %#v %v", found, err)
	}
	read, err := repo.ReadBatch(context.Background(), ReadBatchRequest{Paths: []string{"a.txt", "a.txt", "src/main.go", "escape", "module"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(read.Blobs) != 3 || read.Coverage.Complete || read.Skipped["gitlink"] != 1 {
		t.Fatalf("read: %#v", read)
	}
	for _, blob := range read.Blobs {
		if blob.Source.SHA256 == "" || blob.Source.Revision != fixture.head.String() {
			t.Fatalf("unstable source: %#v", blob.Source)
		}
		if blob.Path == "escape" && (string(blob.Data) != "/etc/passwd" || len(blob.Flags) != 1) {
			t.Fatalf("followed symlink: %#v", blob)
		}
	}
	searched, err := repo.Search(context.Background(), SearchRequest{Query: "needle"})
	if err != nil {
		t.Fatal(err)
	}
	if len(searched.Matches) != 3 || searched.Coverage.Complete || searched.Skipped["binary"] != 1 || searched.Skipped["lfs-pointer-not-hydrated"] != 1 || searched.Skipped["symlink"] != 1 || searched.Skipped["gitlink"] != 1 {
		t.Fatalf("search: %#v", searched)
	}
	refs, err := client.Refs(context.Background(), RefsRequest{Prefix: "refs/heads/"})
	if err != nil || len(refs.Refs) == 0 {
		t.Fatalf("refs: %#v %v", refs, err)
	}
	log, err := repo.Log(context.Background(), LogRequest{})
	if err != nil || len(log.Commits) != 2 || !log.Coverage.Complete || log.Commits[1].OID != fixture.parent.String() {
		t.Fatalf("log: %#v %v", log, err)
	}
	materialized, err := repo.Materialize(context.Background(), MaterializeRequest{Full: true})
	if err != nil {
		t.Fatal(err)
	}
	defer materialized.Cleanup()
	if materialized.Materialized != 2 || materialized.Coverage.Complete || materialized.IndexCoverage.Complete {
		t.Fatalf("materialize: %#v", materialized)
	}
	if _, err := os.Lstat(filepath.Join(materialized.Directory, "escape")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("materialized symlink", err)
	}
	body, err := os.ReadFile(filepath.Join(materialized.Directory, "src", "main.go"))
	if err != nil || string(body) != "package fixture\n// needle three\n" {
		t.Fatalf("materialized content %q %v", body, err)
	}
	st, err := os.Stat(filepath.Join(materialized.Directory, "src", "main.go"))
	if err != nil || st.Mode().Perm() != 0600 {
		t.Fatalf("unsafe mode: %v %v", st, err)
	}
	selected, err := repo.Materialize(context.Background(), MaterializeRequest{Paths: []string{"src", "src/main.go"}})
	if err != nil {
		t.Fatal(err)
	}
	defer selected.Cleanup()
	if selected.Materialized != 1 || !selected.Coverage.Complete || selected.IndexCoverage.Complete || selected.IndexCoverage.Reason != "selected-source" {
		t.Fatalf("selected materialize: %#v", selected)
	}
	// A client-pinned snapshot does not change when live refs move.
	server.mu.Lock()
	fixture.head = fixture.parent
	server.mu.Unlock()
	if repo.Snapshot().Commit != opened.Snapshot.Commit {
		t.Fatal("mutable snapshot")
	}
}
func TestLocalBareFixtureDoesNotCheckoutOrRunHooks(t *testing.T) {
	testEnvironment(t)
	fixture := newFixture(t)
	bare := fixture.bare(t)
	marker := filepath.Join(t.TempDir(), "hook-ran")
	hook := filepath.Join(bare, "hooks", "post-checkout")
	if err := os.MkdirAll(filepath.Dir(hook), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hook, []byte("#!/bin/sh\ntouch '"+marker+"'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	// A local repository cannot opt into uploadpack.packObjectsHook, including
	// through config includes; only protected host configuration can enable it.
	config := []byte("[core]\n bare = true\n repositoryformatversion = 0\n[uploadpack]\n packObjectsHook = touch '" + marker + "'\n")
	if err := os.WriteFile(filepath.Join(bare, "config"), config, 0600); err != nil {
		t.Fatal(err)
	}
	client, err := New(Config{URL: bare, Transport: Local, AccessScope: "local-fixture", CacheDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	repo, _, err := client.Open(context.Background(), OpenRequest{Ref: "main"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := repo.Read(context.Background(), "a.txt")
	if err != nil || len(got.Blobs) != 1 || string(got.Blobs[0].Data) != "needle one\nneedle two\n" {
		t.Fatalf("local read %#v %v", got, err)
	}
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("executed hook: %v", err)
	}
	if _, err := os.Stat(filepath.Join(bare, "a.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("created checkout")
	}
}
func TestContinuationAcrossClients(t *testing.T) {
	testEnvironment(t)
	f := newFixture(t)
	cfg := Config{URL: f.bare(t), Transport: Local, AccessScope: "owner", CacheDir: t.TempDir(), ContinuationKey: make([]byte, 32)}
	ctx := context.Background()
	open := func(c Config, ref string) *Repository {
		t.Helper()
		repo, _, err := Open(ctx, c, OpenRequest{Ref: ref})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { repo.Close() })
		return repo
	}
	first, err := open(cfg, "main").List(ctx, ListRequest{Limit: 1})
	if err != nil || first.Coverage.Next == "" {
		t.Fatalf("first page: %v %v", first, err)
	}
	page := ListRequest{Next: first.Coverage.Next}
	pin := f.head.String()
	next, err := open(cfg, pin).List(ctx, page)
	if err != nil || len(next.Entries) == 0 || next.Entries[0].Path == first.Entries[0].Path {
		t.Fatalf("resume: %v %v", next, err)
	}
	otherKey, otherScope := cfg, cfg
	otherKey.ContinuationKey = []byte(strings.Repeat("x", 32))
	otherScope.AccessScope = "other"
	for _, repo := range []*Repository{open(otherKey, pin), open(otherScope, pin), open(cfg, f.parent.String())} {
		if _, err := repo.List(ctx, page); !errors.Is(err, ErrContinuation) {
			t.Fatalf("replayed cursor: %v", err)
		}
	}
	for _, n := range []int{0, 31, 33} {
		cfg.ContinuationKey = make([]byte, n)
		if _, err := New(cfg); err == nil {
			t.Fatalf("accepted key length %d", n)
		}
	}
}
func TestContinuationsBindQuerySnapshotAndPrincipal(t *testing.T) {
	testEnvironment(t)
	server := serveFixture(t, newFixture(t))
	client := server.client(t, "principal-a", Limits{})
	repo, _, err := client.Open(context.Background(), OpenRequest{})
	if err != nil {
		t.Fatal(err)
	}
	first, err := repo.Search(context.Background(), SearchRequest{Query: "needle", Limit: 1})
	if err != nil || first.Coverage.Complete || first.Coverage.Next == "" || len(first.Matches) != 1 {
		t.Fatalf("first page %#v %v", first, err)
	}
	next, err := repo.Search(context.Background(), SearchRequest{Query: "needle", Limit: 1, Next: first.Coverage.Next})
	if err != nil || len(next.Matches) != 1 || next.Matches[0].Line != 2 {
		t.Fatalf("line resume %#v %v", next, err)
	}
	if _, err := repo.Search(context.Background(), SearchRequest{Query: "different", Next: first.Coverage.Next}); !errors.Is(err, ErrContinuation) {
		t.Fatal("query token replay", err)
	}
	altered := first.Coverage.Next[:len(first.Coverage.Next)-2] + "xx"
	if _, err := repo.Search(context.Background(), SearchRequest{Query: "needle", Next: altered}); !errors.Is(err, ErrContinuation) {
		t.Fatal("tampered token", err)
	}
	other := server.client(t, "principal-b", Limits{})
	otherRepo, _, err := other.Open(context.Background(), OpenRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := otherRepo.Search(context.Background(), SearchRequest{Query: "needle", Next: first.Coverage.Next}); !errors.Is(err, ErrContinuation) {
		t.Fatal("cross-principal token replay", err)
	}
	list, err := repo.List(context.Background(), ListRequest{Recursive: true, Limit: 1})
	if err != nil || list.Coverage.Next == "" {
		t.Fatalf("list page %#v %v", list, err)
	}
	remainder, err := repo.List(context.Background(), ListRequest{Recursive: true, Next: list.Coverage.Next})
	if err != nil || len(remainder.Entries) != 6 || remainder.Entries[0].Path == list.Entries[0].Path {
		t.Fatalf("list resume %#v %v", remainder, err)
	}
}
func TestProtocolRejectsIncompletePacksAndUnsupportedFeatures(t *testing.T) {
	testEnvironment(t)
	for _, mode := range []string{"checksum", "trailing", "filter", "filter-rejected", "sha256", "progress"} {
		t.Run(mode, func(t *testing.T) {
			fixture := newFixture(t)
			server := serveFixture(t, fixture)
			limits := Limits{}
			switch mode {
			case "checksum":
				server.corrupt = true
			case "trailing":
				server.trailing = true
			case "filter":
				server.filter = false
			case "filter-rejected":
				server.rejectFilter = true
			case "sha256":
				server.format = "sha256"
			case "progress":
				server.progress = 20
				limits.MaxWireBytes = 4096
			}
			client := server.client(t, mode, limits)
			_, result, err := client.Open(context.Background(), OpenRequest{})
			if err == nil || result.Coverage.Complete {
				t.Fatalf("accepted hostile %s: %#v %v", mode, result, err)
			}
			if mode == "filter" || mode == "filter-rejected" || mode == "sha256" {
				var unsupported *UnsupportedError
				if !errors.As(err, &unsupported) {
					t.Fatalf("not typed: %T %v", err, err)
				}
			}
			entries, readErr := os.ReadDir(client.cache.dir)
			if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
				t.Fatal(readErr)
			}
			for _, entry := range entries {
				if entry.Name() != ".lock" {
					t.Fatalf("published unvalidated object %s", entry.Name())
				}
			}
		})
	}
}
func TestQueryPathAndMaterializeBudgets(t *testing.T) {
	testEnvironment(t)
	server := serveFixture(t, newFixture(t))
	client := server.client(t, "limits", Limits{MaxQueryBytes: 8})
	repo, _, err := client.Open(context.Background(), OpenRequest{})
	if err != nil {
		t.Fatal(err)
	}
	for _, query := range []SearchRequest{{Query: ""}, {Query: strings.Repeat("x", 9)}, {Query: "[", Regex: true}, {Path: "../escape", Query: "x"}} {
		got, err := repo.Search(context.Background(), query)
		if err == nil || got.Coverage.Complete {
			t.Fatalf("accepted invalid query %#v %#v %v", query, got, err)
		}
	}
	for _, path := range []string{"../secret", "/etc/passwd", "src/../a.txt", ".git/config", "src\\main.go"} {
		if _, err := repo.Read(context.Background(), path); !errors.Is(err, ErrUnsafePath) {
			t.Fatalf("unsafe path %q: %v", path, err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	got, err := repo.Search(ctx, SearchRequest{Query: "needle"})
	if !errors.Is(err, context.Canceled) || got.Coverage.Complete {
		t.Fatalf("cancellation %#v %v", got, err)
	}
	if _, err := repo.Materialize(context.Background(), MaterializeRequest{}); err == nil {
		t.Fatal("implicit full materialization")
	}
	if _, err := repo.Materialize(context.Background(), MaterializeRequest{Full: true, Paths: []string{"a.txt"}}); err == nil {
		t.Fatal("ambiguous materialization scope")
	}
	hostile := filepath.Join(t.TempDir(), "scratch-link")
	if err := os.Symlink(t.TempDir(), hostile); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Materialize(context.Background(), MaterializeRequest{Full: true, ScratchDir: hostile}); !errors.Is(err, ErrCache) {
		t.Fatalf("symlink scratch parent %v", err)
	}
}
func TestCacheScopeHashVerificationAndRemoteMembership(t *testing.T) {
	testEnvironment(t)
	fixture := newFixture(t)
	root := t.TempDir()
	bare := fixture.bare(t)
	a, err := New(Config{URL: bare, Transport: Local, AccessScope: "a", CacheDir: root})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := New(Config{URL: bare, Transport: Local, AccessScope: "b", CacheDir: root})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	raw := fixture.objects[fixture.paths["a.txt"]]
	if err := a.cache.putBatch(context.Background(), []pack.Raw{raw}); err != nil {
		t.Fatal(err)
	}
	if _, _, found, err := b.cache.get(raw.OID, 1024); err != nil || found {
		t.Fatalf("cross-scope cache hit: %v %v", found, err)
	}
	if err := os.WriteFile(filepath.Join(a.cache.dir, raw.OID.String()), []byte{byte(object.Blob), 'x'}, 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := a.cache.get(raw.OID, 1024); !errors.Is(err, ErrCache) {
		t.Fatalf("unchecked hash %v", err)
	}
	server := serveFixture(t, fixture)
	remote := server.client(t, "membership", Limits{})
	// Pre-populate even this domain; access must still be proven live on Open.
	if err := remote.cache.putBatch(context.Background(), []pack.Raw{fixture.objects[fixture.head]}); err != nil {
		t.Fatal(err)
	}
	server.deny = true
	if _, result, err := remote.Open(context.Background(), OpenRequest{Ref: fixture.head.String()}); err == nil || result.Coverage.Complete {
		t.Fatalf("cache granted membership %#v %v", result, err)
	}
}
func TestCacheRefusesSymlinkFilesAndEnforcesQuota(t *testing.T) {
	testEnvironment(t)
	cache := &objectCache{dir: filepath.Join(t.TempDir(), "cache"), max: 25}
	defer cache.close()
	var raws []pack.Raw
	for _, body := range []string{"aaaaaaaaaa", "bbbbbbbbbb", "cccccccccc"} {
		data := []byte(body)
		raws = append(raws, pack.Raw{OID: object.Hash(object.Blob, data), Type: object.Blob, Data: data})
	}
	if err := cache.putBatch(context.Background(), raws); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(cache.dir)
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
	}
	if total > cache.max {
		t.Fatalf("cache grew to %d > %d", total, cache.max)
	}
	target := filepath.Join(t.TempDir(), "private")
	if err := os.WriteFile(target, []byte("do not touch"), 0600); err != nil {
		t.Fatal(err)
	}
	oid := raws[0].OID
	_ = os.Remove(filepath.Join(cache.dir, oid.String()))
	if err := os.Symlink(target, filepath.Join(cache.dir, oid.String())); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := cache.get(oid, 100); !errors.Is(err, ErrCache) {
		t.Fatalf("followed cache symlink: %v", err)
	}
	if err := cache.putBatch(context.Background(), raws[:1]); !errors.Is(err, ErrCache) {
		t.Fatalf("overwrote cache symlink: %v", err)
	}
	data, err := os.ReadFile(target)
	if err != nil || string(data) != "do not touch" {
		t.Fatalf("modified unrelated target %q %v", data, err)
	}
}
