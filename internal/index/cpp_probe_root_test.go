package index

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/neur0map/prowl/internal/cppcommands"
)

func TestCppProbesUsePinnedRootAfterReplacement(t *testing.T) {
	parent := t.TempDir()
	root, replacement := filepath.Join(parent, "project"), filepath.Join(parent, "replacement")
	for _, dir := range []string{root, replacement} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "shared.h"), []byte("int original;\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(replacement, "shared.h"), 0o700); err != nil {
		t.Fatal(err)
	}
	db := cppcommands.Database{"source.cpp": {{Valid: true, User: []string{root}}}}
	includes := map[string][]cppInclude{"source.cpp": {{path: "shared.h", system: true}}}
	pinned, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer pinned.Close()
	original, err := cppContextProbesRoot(context.Background(), root, pinned, db, includes)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(root, filepath.Join(parent, "original")); err != nil {
		t.Skipf("cannot replace open directory: %v", err)
	}
	if err := os.Symlink(replacement, root); err != nil {
		t.Skipf("cannot create symbolic link: %v", err)
	}
	got, err := cppContextProbesRoot(context.Background(), root, pinned, db, includes)
	if err != nil || !reflect.DeepEqual(got, original) {
		t.Fatalf("C++ probes followed replacement: got %v, want %v, error %v", got, original, err)
	}
}
