package index

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/neur0map/prowl/internal/store"
)

func TestGraphUsesIndexRootWhenProjectPathReplaced(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "project")
	replacement := filepath.Join(base, "replacement")
	for _, d := range []string{root, replacement} {
		if err := os.Mkdir(d, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for name, contents := range map[string]string{"source.cpp": "#include <header.h>\n", "header.h": "// header\n", "compile_commands.json": "[{\"directory\":\"" + root + "\",\"file\":\"source.cpp\",\"arguments\":[\"clang++\",\"-I\",\".\",\"source.cpp\"]}]"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(replacement, "header.h"), 0700); err != nil {
		t.Fatal(err)
	}
	s, err := store.Open(filepath.Join(base, "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	swapped := false
	_, err = IndexWithOptionsProgressContext(context.Background(), s, root, Options{}, func(p Progress) error {
		if p.Phase == "resolving" && !swapped {
			if err := os.Rename(root, filepath.Join(base, "original")); err != nil {
				return err
			}
			if err := os.Symlink(replacement, root); err != nil {
				return err
			}
			swapped = true
		}
		return nil
	})
	if !swapped || !errors.Is(err, ErrSourcesChanged) {
		t.Fatalf("swapped=%v, error=%v; want changed root", swapped, err)
	}
	files, err := s.AllFiles()
	if err != nil {
		t.Fatal(err)
	}
	var header int64
	for _, f := range files {
		if f.RelPath == "header.h" {
			header = f.ID
		}
	}
	edges, err := s.IncomingEdges("file", header, "includes_system")
	if err != nil || len(edges) != 1 {
		t.Fatalf("pinned header edges=%+v, err=%v", edges, err)
	}
}

func TestSnapshotRootIdentityRejectsReplacementAtIndexHandoff(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "project")
	replacement := filepath.Join(base, "replacement")
	for _, d := range []string{root, replacement} {
		if err := os.Mkdir(d, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "source.cpp"), []byte("int value;\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	options := Options{}
	snapshot, err := SourceSnapshotWithOptionsContext(context.Background(), root, options)
	if err != nil {
		t.Fatal(err)
	}
	options.ExpectedRoot = snapshot.RootIdentity
	if err := os.Rename(root, filepath.Join(base, "original")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(replacement, root); err != nil {
		t.Fatal(err)
	}
	s, err := store.Open(filepath.Join(base, "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	_, err = IndexWithOptionsContext(context.Background(), s, root, options)
	if !errors.Is(err, ErrSourcesChanged) {
		t.Fatalf("index error = %v, want ErrSourcesChanged", err)
	}
	_, err = SourceSnapshotWithOptionsContext(context.Background(), root, options)
	if !errors.Is(err, ErrSourcesChanged) {
		t.Fatalf("snapshot error = %v, want ErrSourcesChanged", err)
	}
}

func TestValidateSnapshotRejectsOutsideSymlink(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "project")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(root, "source.cpp")
	contents := []byte("int source;\n")
	if err := os.WriteFile(src, contents, 0600); err != nil {
		t.Fatal(err)
	}
	s, err := store.Open(filepath.Join(base, "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := IndexWithOptionsContext(context.Background(), s, root, Options{}); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(base, "outside.cpp")
	if err := os.WriteFile(outside, contents, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(src); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, src); err != nil {
		t.Fatal(err)
	}
	if err := ValidateSnapshotWithExpectedContext(context.Background(), s, root, Options{}, []string{"source.cpp"}); err == nil {
		t.Fatal("validation followed an outside symlink")
	}
}
