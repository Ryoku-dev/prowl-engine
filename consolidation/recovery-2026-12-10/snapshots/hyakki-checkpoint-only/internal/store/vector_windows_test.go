package store

import (
	"strings"
	"testing"
)

func TestVectorWindowsFindSuffixAndDeduplicateChunks(t *testing.T) {
	s := openTmp(t)
	fid, err := s.UpsertFile(File{RelPath: "long.go", Lang: "go", Hash: "a", Size: 1, MTime: 1})
	if err != nil {
		t.Fatal(err)
	}
	text := "prefix\nwindow one\nwindow two\nsuffix"
	if err := s.ReplaceFileGraph(fid, nil, nil, nil, []Chunk{{StartLine: 10, EndLine: 13, Text: text}}); err != nil {
		t.Fatal(err)
	}
	other, err := s.UpsertFile(File{RelPath: "other.go", Lang: "go", Hash: "b", Size: 1, MTime: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceFileGraph(other, nil, nil, nil, []Chunk{{StartLine: 1, EndLine: 1, Text: "other"}}); err != nil {
		t.Fatal(err)
	}
	chunks, err := s.ChunksWithoutVectors(0)
	if err != nil || len(chunks) != 2 {
		t.Fatalf("chunks=%v err=%v", chunks, err)
	}
	if err := s.EnableVectors(2, "test"); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertChunkVectorWindows(chunks[0].ID, []VectorWindow{
		{Start: 0, End: 6, Vector: []float32{0, 1}},
		{Start: 7, End: 17, Vector: []float32{1, 0}},
		{Start: 18, End: 28, Vector: []float32{1, 0}},
		{Start: 29, End: len(text), Vector: []float32{1, 0}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertChunkVectorWindows(chunks[1].ID, []VectorWindow{{Start: 0, End: 5, Vector: []float32{0.8, 0.2}}}); err != nil {
		t.Fatal(err)
	}
	hits, err := s.VectorSearch([]float32{1, 0}, 2)
	if err != nil || len(hits) != 2 || hits[0].File != "long.go" || hits[1].File != "other.go" {
		t.Fatalf("hits=%+v err=%v", hits, err)
	}
	if hits[0].StartLine < 11 || !strings.Contains(hits[0].Snippet, "window") && !strings.Contains(hits[0].Snippet, "suffix") {
		t.Fatalf("missing matching window source: %+v", hits[0])
	}
	if err := s.DeleteFileByPath("long.go"); err != nil {
		t.Fatal(err)
	}
	hits, err = s.VectorSearch([]float32{1, 0}, 2)
	if err != nil || len(hits) != 1 || hits[0].File != "other.go" {
		t.Fatalf("stale windows after delete: %+v err=%v", hits, err)
	}
}
