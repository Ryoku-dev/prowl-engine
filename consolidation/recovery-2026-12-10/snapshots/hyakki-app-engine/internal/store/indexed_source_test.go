package store

import (
	"fmt"
	"path/filepath"
	"testing"
)

func TestIndexedSourceReconstructsGapsAndRejectsOverlap(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "i.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	id, err := s.UpsertFile(File{RelPath: "x.py", Lang: "python", Hash: "x", Size: 50, MTime: 1})
	if err != nil {
		t.Fatal(err)
	}
	chunks := []Chunk{{StartLine: 1, EndLine: 1, Text: "import a"}, {StartLine: 3, EndLine: 4, Text: "def f():\n    a()"}}
	if err := s.ReplaceFileGraph(id, nil, nil, nil, chunks); err != nil {
		t.Fatal(err)
	}
	text, ok, err := s.IndexedSource("x.py")
	if err != nil || !ok || text != "import a\n\ndef f():\n    a()" {
		t.Fatalf("got %q %v %v", text, ok, err)
	}
	chunks = append(chunks, Chunk{StartLine: 4, EndLine: 4, Text: "overlap"})
	if err := s.ReplaceFileGraph(id, nil, nil, nil, chunks); err != nil {
		t.Fatal(err)
	}
	_, ok, err = s.IndexedSource("x.py")
	if err != nil || ok {
		t.Fatalf("overlap accepted %v %v", ok, err)
	}
}

func TestReferenceChunksFindsUnderscoredAndPunctuationNames(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "i.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	id, err := s.UpsertFile(File{RelPath: "x.ts", Lang: "typescript", Hash: "x", Size: 1, MTime: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceFileGraph(id, nil, nil, nil, []Chunk{{StartLine: 1, EndLine: 1, Text: "MAX_RESPONSE_BYTES(); $();"}}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"MAX_RESPONSE_BYTES", "$"} {
		chunks, err := s.ReferenceChunks(name)
		if err != nil || len(chunks) != 1 {
			t.Fatalf("%q: %v, %v", name, chunks, err)
		}
	}
}

func TestWalkReferenceChunksStopsAtRequestedResult(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "i.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for i := 0; i < 100; i++ {
		id, err := s.UpsertFile(File{RelPath: fmt.Sprintf("file%03d.ts", i), Lang: "typescript", Hash: "x", Size: 1, MTime: 1})
		if err != nil {
			t.Fatal(err)
		}
		if err := s.ReplaceFileGraph(id, nil, nil, nil, []Chunk{{StartLine: 1, EndLine: 1, Text: "Save();"}}); err != nil {
			t.Fatal(err)
		}
	}
	seen := 0
	if err := s.WalkReferenceChunks("Save", func(chunk ChunkBody) (bool, error) { seen++; return seen < 3, nil }); err != nil {
		t.Fatal(err)
	}
	if seen != 3 {
		t.Fatalf("visited %d chunks, want 3", seen)
	}
}
