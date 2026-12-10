package index

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/neur0map/prowl/internal/cppcommands"
)

func cppSharedContextFixture(t testing.TB, n int) (string, cppcommands.Database, map[string][]cppInclude) {
	t.Helper()
	root := t.TempDir()
	for _, name := range []string{"shared.h", "inner.h"} {
		if err := os.WriteFile(filepath.Join(root, name), nil, 0644); err != nil {
			t.Fatal(err)
		}
	}
	db := make(cppcommands.Database, n)
	includes := map[string][]cppInclude{"shared.h": {{path: "inner.h", system: true}}, "inner.h": nil}
	for i := 0; i < n; i++ {
		file := fmt.Sprintf("src%d.cpp", i)
		db[file] = []cppcommands.Search{{Valid: true, User: []string{root}, ResponseFiles: []string{fmt.Sprint(i)}}}
		includes[file] = []cppInclude{{path: "shared.h", system: true}}
	}
	return root, db, includes
}

func TestCppContextDeduplicatesSharedHeaderSearch(t *testing.T) {
	root, db, includes := cppSharedContextFixture(t, 1000)
	probes, err := cppContextProbes(context.Background(), root, db, includes)
	if err != nil {
		t.Fatal(err)
	}
	if len(probes) != 1001 {
		t.Fatalf("got %d filesystem probes for 1000 translation units and one shared header, want 1001", len(probes))
	}
}

func TestCppContextProbesCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := cppContextProbes(ctx, t.TempDir(), cppcommands.Database{"source.cpp": {{Valid: true}}}, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want canceled", err)
	}
}

func BenchmarkCppContextSharedHeaders(b *testing.B) {
	root, db, includes := cppSharedContextFixture(b, 1000)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := cppContextProbes(context.Background(), root, db, includes); err != nil {
			b.Fatal(err)
		}
	}
}
