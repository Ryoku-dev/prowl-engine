package graph

import (
	"github.com/neur0map/prowl/internal/store"
	"os"
	"path/filepath"
	"testing"
)

func TestCppConditionSourceRootlessAndUnreadable(t *testing.T) {
	s, err := store.Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	mk := func(path string) int64 {
		id, err := s.UpsertFile(store.File{RelPath: path, Lang: "cpp", Hash: path})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	source := mk("source.cpp")
	target := mk("target.h")
	set := func(chunks []store.Chunk) {
		t.Helper()
		if err := s.ReplaceFileGraph(source, nil, nil, []store.RawEdge{{Kind: "includes", Raw: "target.h", Line: 1}}, chunks); err != nil {
			t.Fatal(err)
		}
	}
	check := func(want int) {
		t.Helper()
		edges, err := s.IncomingEdges("file", target, "includes")
		if err != nil || len(edges) != want {
			t.Fatalf("edges %+v, %v, want %d", edges, err, want)
		}
	}
	set([]store.Chunk{{StartLine: 1, EndLine: 1, Text: "#include \"target.h\""}})
	if err := Resolve(s); err != nil {
		t.Fatal(err)
	}
	check(1)
	set(nil)
	if err := ResolveAtRoot(s, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	check(0)
}

func TestCppConditionSourceRejectsOutsideSymlink(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(t.TempDir(), "outside.cpp")
	if err := os.WriteFile(outside, []byte("#include \"target.h\"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "source.cpp")); err != nil {
		t.Skip(err)
	}
	s, err := store.Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	source, err := s.UpsertFile(store.File{RelPath: "source.cpp", Lang: "cpp", Hash: "a"})
	if err != nil {
		t.Fatal(err)
	}
	target, err := s.UpsertFile(store.File{RelPath: "target.h", Lang: "cpp", Hash: "b"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceFileGraph(source, nil, nil, []store.RawEdge{{Kind: "includes", Raw: "target.h", Line: 1}}, nil); err != nil {
		t.Fatal(err)
	}
	if err := ResolveAtRoot(s, root); err != nil {
		t.Fatal(err)
	}
	edges, err := s.IncomingEdges("file", target, "includes")
	if err != nil || len(edges) != 0 {
		t.Fatalf("outside symlink yielded edge %+v %v", edges, err)
	}
}
