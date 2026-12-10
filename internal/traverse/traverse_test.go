package traverse

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/neur0map/prowl/internal/index"
	"github.com/neur0map/prowl/internal/store"
)

func graphFixture(t *testing.T) (*Service, string) {
	t.Helper()
	root := t.TempDir()
	files := map[string]string{"go.mod": "module fixture\n\ngo 1.26\n", "main.go": "package main\nimport \"fixture/cache\"\nfunc main() { cache.Get() }\n", "cache/cache.go": "package cache\nimport \"fixture/storage\"\nfunc Get() { storage.Read() }\n", "storage/storage.go": "package storage\nfunc Read() {}\n"}
	for path, text := range files {
		full := filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	database, err := store.Open(filepath.Join(root, "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	if _, err := index.IndexWithOptions(database, root, index.Options{Languages: []string{"go"}}); err != nil {
		t.Fatal(err)
	}
	return &Service{Store: database}, root
}

func TestTraversalFollowsOnlyRequestedDepthAndReportsNodeLimits(t *testing.T) {
	service, _ := graphFixture(t)
	ctx := context.Background()
	one, err := service.Traverse(ctx, Request{Path: "main.go", Direction: "out", Depth: 1})
	if err != nil {
		t.Fatal(err)
	}
	cache, storage := false, false
	for _, node := range one.Nodes {
		cache = cache || node.Path == "cache/cache.go"
		storage = storage || node.Path == "storage/storage.go"
	}
	if !cache || storage {
		t.Fatalf("one-hop boundary failed: %+v", one)
	}
	two, err := service.Traverse(ctx, Request{Path: "main.go", Direction: "out", Depth: 2})
	if err != nil {
		t.Fatal(err)
	}
	storage = false
	for _, node := range two.Nodes {
		storage = storage || node.Path == "storage/storage.go"
	}
	if !storage {
		t.Fatalf("second hop missing: %+v", two)
	}
	limited, err := service.Traverse(ctx, Request{Path: "main.go", Direction: "out", MaxNodes: 1})
	if err != nil {
		t.Fatal(err)
	}
	if !limited.Truncated || len(limited.Nodes) != 1 {
		t.Fatalf("node cap silently exceeded: %+v", limited)
	}
	if _, err := service.Traverse(ctx, Request{Path: "../outside.go"}); err == nil {
		t.Fatal("escaping graph seed accepted")
	}
	if _, err := service.Traverse(ctx, Request{Path: "main.go", Depth: 5}); err == nil {
		t.Fatal("unbounded traversal depth accepted")
	}
}

func TestGraphProvenanceDoesNotClaimRuntimeCalls(t *testing.T) {
	unknown := Annotate(store.Relationship{Source: "a.go", Raw: "Missing", Kind: "uses", Line: 20})
	if unknown.Resolution != "unresolved" || unknown.Target != "" {
		t.Fatalf("invented binding: %+v", unknown)
	}
	pkg := Annotate(store.Relationship{Source: "a.go", Target: "b.go", Kind: "pkg", Resolved: true})
	if !strings.Contains(pkg.Provenance, "not a proven symbol call") {
		t.Fatalf("synthetic edge overclaimed: %+v", pkg)
	}
	call := Annotate(store.Relationship{Source: "a.go", Target: "b.go", Kind: "uses", Line: 12, TargetLine: 80, TargetName: "Read", Resolved: true})
	if call.Line != 12 || call.TargetLine != 80 || !strings.Contains(call.Provenance, "not runtime") {
		t.Fatalf("relationship evidence lost: %+v", call)
	}
}

func TestModularitySeparatesDenseGroupsAcrossOneBridge(t *testing.T) {
	files := make([]store.CommunityFile, 0, 6)
	for _, name := range []string{"a", "b", "c", "d", "e", "f"} {
		files = append(files, store.CommunityFile{Path: name})
	}
	links := []store.CommunityLink{{Source: "a", Target: "b"}, {Source: "b", Target: "c"}, {Source: "c", Target: "a"}, {Source: "d", Target: "e"}, {Source: "e", Target: "f"}, {Source: "f", Target: "d"}, {Source: "c", Target: "d"}}
	groups := modularityGroups(files, links)
	want := [][]string{{"a", "b", "c"}, {"d", "e", "f"}}
	if !reflect.DeepEqual(groups, want) {
		t.Fatalf("bridge collapsed communities: %v", groups)
	}
	for repeat := 0; repeat < 5; repeat++ {
		if !reflect.DeepEqual(groups, modularityGroups(files, links)) {
			t.Fatal("community grouping is nondeterministic")
		}
	}
}

func TestOrientationCachesOnlyCurrentSourceGeneration(t *testing.T) {
	service, root := graphFixture(t)
	ctx := context.Background()
	if err := service.Store.SetMeta("reference_generation", "first"); err != nil {
		t.Fatal(err)
	}
	first, err := service.Orient(ctx, OrientRequest{})
	if err != nil {
		t.Fatal(err)
	}
	again, err := service.Orient(ctx, OrientRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(first, again) {
		t.Fatal("same-generation orientation changed")
	}
	if len(first.Groups) == 0 {
		t.Fatal("no structural communities returned")
	}
	if err := os.WriteFile(filepath.Join(root, "extra.go"), []byte("package main\nfunc Extra() {}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := index.IndexWithOptions(service.Store, root, index.Options{Languages: []string{"go"}}); err != nil {
		t.Fatal(err)
	}
	if err := service.Store.SetMeta("reference_generation", "second"); err != nil {
		t.Fatal(err)
	}
	updated, err := service.Orient(ctx, OrientRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if updated.Generation != "second" || updated.TotalFiles <= first.TotalFiles {
		t.Fatalf("stale orientation cache reused: %+v", updated)
	}
	if _, err := service.Orient(ctx, OrientRequest{Generation: "first"}); err == nil {
		t.Fatal("stale generation accepted")
	}
	partial, err := service.Orient(ctx, OrientRequest{MaxNodes: 1})
	if err != nil {
		t.Fatal(err)
	}
	if !partial.Partial || partial.SampledFiles != 1 {
		t.Fatalf("sampling hidden: %+v", partial)
	}
}
