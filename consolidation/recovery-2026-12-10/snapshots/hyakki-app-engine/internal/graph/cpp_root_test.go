package graph

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/neur0map/prowl/internal/cppcommands"
	"github.com/neur0map/prowl/internal/store"
)

func TestCppGraphProbesStayOnPinnedRoot(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "project")
	replacement := filepath.Join(base, "replacement")
	for _, dir := range []string{root, replacement} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "header.h"), []byte("// header\n"), 0600); err != nil {
		t.Fatal(err)
	}
	// A directory at the replacement location must not shadow the pinned header.
	if err := os.Mkdir(filepath.Join(replacement, "header.h"), 0700); err != nil {
		t.Fatal(err)
	}
	pinned, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer pinned.Close()
	if err := os.Rename(root, filepath.Join(base, "original")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(replacement, root); err != nil {
		t.Fatal(err)
	}
	files := map[string]int64{"header.h": 2, "source.cpp": 1}
	search := cppcommands.Search{Valid: true, User: []string{root}, Forced: []cppcommands.ForcedInclude{{Path: "header.h", Directory: root}}}
	edge := store.EdgeRow{File: "source.cpp", Kind: "includes_system", Raw: "header.h", Line: 1}
	id, ok := resolveCppInclude(root, pinned, edge, []cppcommands.Search{search}, files, []byte("#include <header.h>\n"), cppcommands.NewConditionCache(1024))
	if !ok || id != 2 {
		t.Fatalf("include resolved to %d, %v; want pinned header", id, ok)
	}
	if got := cppForcedTarget(root, pinned, search.Forced[0], search, files); got != 2 {
		t.Fatalf("forced header resolved to %d; want pinned header", got)
	}
}
