package store

import (
	"strings"
	"testing"
)

func TestVectorSearchBeyondSQLiteVecNeighborLimit(t *testing.T) {
	s := openTmp(t)
	mk := func(path, text string) int64 {
		id, err := s.UpsertFile(File{RelPath: path, Lang: "go", Hash: path, Size: 1, MTime: 1})
		if err != nil {
			t.Fatal(err)
		}
		if err := s.ReplaceFileGraph(id, nil, nil, nil, []Chunk{{StartLine: 1, EndLine: 1, Text: text}}); err != nil {
			t.Fatal(err)
		}
		return id
	}
	mk("crowded.go", strings.Repeat("x", 4101))
	mk("other.go", "ab")
	mk("third.go", "c")
	chunks, err := s.ChunksWithoutVectors(0)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.EnableVectors(2, "test"); err != nil {
		t.Fatal(err)
	}
	long := make([]VectorWindow, 4101)
	for i := range long {
		long[i] = VectorWindow{Start: i, End: i + 1, Vector: []float32{1, 0}}
	}
	if err := s.UpsertChunkVectorWindows(chunks[0].ID, long); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertChunkVectorWindows(chunks[1].ID, []VectorWindow{{Start: 0, End: 1, Vector: []float32{0, 1}}, {Start: 1, End: 2, Vector: []float32{0.95, 0.05}}}); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertChunkVectorWindows(chunks[2].ID, []VectorWindow{{Start: 0, End: 1, Vector: []float32{0.8, 0.2}}}); err != nil {
		t.Fatal(err)
	}
	hits, err := s.VectorSearch([]float32{1, 0}, 2)
	if err != nil || len(hits) != 2 || hits[0].File != "crowded.go" || hits[1].File != "other.go" {
		t.Fatalf("hits=%+v err=%v", hits, err)
	}
	hits, err = s.VectorSearch([]float32{1, 0}, 4097)
	if err != nil || len(hits) != 3 || hits[0].File != "crowded.go" || hits[1].File != "other.go" {
		t.Fatalf("large limit hits=%+v err=%v", hits, err)
	}
}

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
	third, err := s.UpsertFile(File{RelPath: "third.go", Lang: "go", Hash: "c", Size: 1, MTime: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceFileGraph(third, nil, nil, nil, []Chunk{{StartLine: 1, EndLine: 1, Text: "third"}}); err != nil {
		t.Fatal(err)
	}
	chunks, err := s.ChunksWithoutVectors(0)
	if err != nil || len(chunks) != 3 {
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
	if err := s.UpsertChunkVectorWindows(chunks[1].ID, []VectorWindow{{Start: 0, End: 2, Vector: []float32{0, 1}}, {Start: 2, End: 5, Vector: []float32{0.95, 0.05}}}); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertChunkVectorWindows(chunks[2].ID, []VectorWindow{{Start: 0, End: 5, Vector: []float32{0.8, 0.2}}}); err != nil {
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
	if err != nil || len(hits) != 2 || hits[0].File != "other.go" {
		t.Fatalf("stale windows after delete: %+v err=%v", hits, err)
	}
}

func TestVectorWindowsRollbackFailedReplacement(t *testing.T) {
	s := openTmp(t)
	fid, err := s.UpsertFile(File{RelPath: "a.go", Lang: "go", Hash: "h", Size: 1, MTime: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceFileGraph(fid, nil, nil, nil, []Chunk{{StartLine: 1, EndLine: 1, Text: "alpha beta"}}); err != nil {
		t.Fatal(err)
	}
	chunks, _ := s.ChunksWithoutVectors(0)
	if err := s.EnableVectors(2, "test"); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertChunkVectorWindows(chunks[0].ID, []VectorWindow{{Start: 0, End: 5, Vector: []float32{1, 0}}, {Start: 6, End: 10, Vector: []float32{0, 1}}}); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertChunkVectorWindows(chunks[0].ID, []VectorWindow{{Start: 0, End: 5, Vector: []float32{1, 0}}}); err == nil {
		t.Fatal("accepted omitted non-whitespace suffix")
	}
	err = s.UpsertChunkVectorWindows(chunks[0].ID, []VectorWindow{{Start: 0, End: 5, Vector: []float32{0, 1}}, {Start: 6, End: 10, Vector: []float32{1}}})
	if err == nil {
		t.Fatal("invalid dimension accepted")
	}
	hits, err := s.VectorSearch([]float32{1, 0}, 1)
	if err != nil || len(hits) != 1 || hits[0].Snippet != "alpha" {
		t.Fatalf("replacement was not rolled back: %+v err=%v", hits, err)
	}
}

func TestVectorWindowsRejectContentFreeRange(t *testing.T) {
	s := openTmp(t)
	fid, err := s.UpsertFile(File{RelPath: "a.go", Lang: "go", Hash: "h", Size: 1, MTime: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceFileGraph(fid, nil, nil, nil, []Chunk{{StartLine: 1, EndLine: 2, Text: "x\n "}}); err != nil {
		t.Fatal(err)
	}
	chunks, _ := s.ChunksWithoutVectors(0)
	if err := s.EnableVectors(2, "test"); err != nil {
		t.Fatal(err)
	}
	for _, window := range []VectorWindow{{Start: 1, End: 2, Vector: []float32{1, 0}}, {Start: 2, End: 3, Vector: []float32{1, 0}}, {Start: 1, End: 1, Vector: []float32{1, 0}}} {
		if err := s.UpsertChunkVectorWindows(chunks[0].ID, []VectorWindow{window}); err == nil {
			t.Fatalf("accepted content-free range %+v", window)
		}
	}
}

func TestVectorWindowByteOffsetsPreserveUnicodeLines(t *testing.T) {
	s := openTmp(t)
	fid, err := s.UpsertFile(File{RelPath: "a.go", Lang: "go", Hash: "h", Size: 1, MTime: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceFileGraph(fid, nil, nil, nil, []Chunk{{StartLine: 10, EndLine: 12, Text: "αβ\n猫\nσ"}}); err != nil {
		t.Fatal(err)
	}
	chunks, _ := s.ChunksWithoutVectors(0)
	if err := s.EnableVectors(2, "test"); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertChunkVectorWindows(chunks[0].ID, []VectorWindow{{Start: 0, End: 5, Vector: []float32{0, 1}}, {Start: 5, End: 9, Vector: []float32{1, 0}}, {Start: 9, End: 11, Vector: []float32{0.8, 0.2}}}); err != nil {
		t.Fatal(err)
	}
	hits, err := s.VectorSearch([]float32{1, 0}, 1)
	if err != nil || len(hits) != 1 || hits[0].StartLine != 11 || hits[0].EndLine != 11 || hits[0].Snippet != "猫\n" {
		t.Fatalf("unicode hits=%+v err=%v", hits, err)
	}
	if err := s.UpsertChunkVectorWindows(chunks[0].ID, []VectorWindow{{Start: 0, End: 1, Vector: []float32{1, 0}}}); err == nil {
		t.Fatal("accepted a window splitting a UTF-8 rune")
	}
	hits, err = s.VectorSearch([]float32{1, 0}, 1)
	if err != nil || len(hits) != 1 || hits[0].Snippet != "猫\n" {
		t.Fatalf("invalid replacement changed existing window: %+v err=%v", hits, err)
	}
}

func TestLegacyVectorIndexRemainsReadableAndDeletable(t *testing.T) {
	s := openTmp(t)
	fid, err := s.UpsertFile(File{RelPath: "a.go", Lang: "go", Hash: "h", Size: 1, MTime: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceFileGraph(fid, nil, nil, nil, []Chunk{{StartLine: 1, EndLine: 1, Text: "alpha"}}); err != nil {
		t.Fatal(err)
	}
	chunks, _ := s.ChunksWithoutVectors(0)
	if err := s.EnableVectors(2, "old"); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertChunkVector(chunks[0].ID, []float32{1, 0}); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"vec_extra_windows", "vec_primary_offsets", "vec_window_offsets"} {
		if _, err := s.sql().Exec(`DROP TABLE ` + table); err != nil {
			t.Fatal(err)
		}
	}
	hits, err := s.VectorSearch([]float32{1, 0}, 1)
	if err != nil || len(hits) != 1 || hits[0].Snippet != "alpha" {
		t.Fatalf("legacy hits=%+v err=%v", hits, err)
	}
	if err := s.DeleteFileByPath("a.go"); err != nil {
		t.Fatalf("legacy deletion: %v", err)
	}
}
