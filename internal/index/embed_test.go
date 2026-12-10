package index

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/neur0map/prowl/internal/store"
)

// fakeEmbedder is a deterministic stand-in for an embedding model: it maps text
// to a fixed-dim vector by byte folding. It exercises the real storage and
// retrieval paths without needing a live Ollama.
type fakeEmbedder struct{ dim int }

type failingEmbedder struct{}

type failSecondBatch struct{ calls int }

func (f *failSecondBatch) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	f.calls++
	if f.calls == 2 {
		return nil, errors.New("embedding interrupted")
	}
	return (fakeEmbedder{dim: 32}).Embed(ctx, texts)
}

func (failingEmbedder) Embed(context.Context, []string) ([][]float32, error) {
	return nil, errors.New("embedding unavailable")
}

func TestStructuralIndexInvalidatesVectorCompleteness(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "main.go")
	if err := os.WriteFile(file, []byte("package main\nfunc First() {}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	s, err := store.Open(filepath.Join(t.TempDir(), "i.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := Index(s, root, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := BuildVectors(context.Background(), s, fakeEmbedder{dim: 32}, "fake", VectorBudget{}, nil); err != nil {
		t.Fatal(err)
	}
	if !s.VectorsComplete() {
		t.Fatal("expected complete vectors after embedding")
	}
	if err := os.WriteFile(filepath.Join(root, "new.go"), []byte("package main\nfunc Second() {}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Index(s, root, nil); err != nil {
		t.Fatal(err)
	}
	remaining, err := s.CountChunksWithoutVectors()
	if err != nil || remaining == 0 {
		t.Fatalf("remaining=%d err=%v", remaining, err)
	}
	if s.VectorsComplete() {
		t.Fatal("new chunks incorrectly reported as fully embedded")
	}
}

func (f fakeEmbedder) Embed(_ context.Context, texts []string) ([][]float32, error) {
	out := make([][]float32, len(texts))
	for i, t := range texts {
		v := make([]float32, f.dim)
		for j, b := range []byte(t) {
			v[j%f.dim] += float32(b)
		}
		out[i] = v
	}
	return out, nil
}

func (f fakeEmbedder) Generate(_ context.Context, _ string) (string, error) { return "", nil }

func (f fakeEmbedder) Rerank(_ context.Context, _ string, docs []string) ([]int, error) {
	order := make([]int, len(docs))
	for i := range order {
		order[i] = i
	}
	return order, nil
}

func TestBuildVectors(t *testing.T) {
	s, err := store.Open(filepath.Join(t.TempDir(), "i.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	root := filepath.Join("..", "..", "testdata", "sample-config")
	if _, err := Index(s, root, nil); err != nil {
		t.Fatal(err)
	}

	pending, _ := s.ChunksWithoutVectors(0)
	if len(pending) == 0 {
		t.Fatal("no chunks to embed")
	}

	pass, err := BuildVectors(context.Background(), s, fakeEmbedder{dim: 32}, "fake", VectorBudget{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if pass.Embedded != len(pending) {
		t.Fatalf("embedded %d, want %d", pass.Embedded, len(pending))
	}
	if pass.Remaining != 0 {
		t.Fatalf("remaining %d after full drain, want 0", pass.Remaining)
	}
	if !s.VectorsReady() || !s.VectorsComplete() {
		t.Fatalf("ready=%v complete=%v after full build", s.VectorsReady(), s.VectorsComplete())
	}
	if left, _ := s.ChunksWithoutVectors(0); len(left) != 0 {
		t.Fatalf("%d chunks still without vectors", len(left))
	}

	// Incremental: a second run embeds nothing.
	if again, err := BuildVectors(context.Background(), s, fakeEmbedder{dim: 32}, "fake", VectorBudget{}, nil); err != nil || again.Embedded != 0 {
		t.Fatalf("re-run embedded %d err=%v, want 0", again.Embedded, err)
	}

	// A vector search returns results.
	hits, err := s.VectorSearch(make([]float32, 32), 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) == 0 {
		t.Fatal("vector search returned nothing")
	}
}

// Embedding a large repo is tens of minutes of model round trips, so no single
// pass can be assumed to finish. Each budgeted pass must keep its work and the
// next one must resume from the backlog instead of starting over.
func TestBuildVectorsResumesAcrossBudgetedPasses(t *testing.T) {
	s, err := store.Open(filepath.Join(t.TempDir(), "i.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := Index(s, filepath.Join("..", "..", "testdata", "sample-config"), nil); err != nil {
		t.Fatal(err)
	}
	total, err := s.CountChunksWithoutVectors()
	if err != nil {
		t.Fatal(err)
	}
	if total < 3 {
		t.Fatalf("fixture has %d chunks, need at least 3 to test partial passes", total)
	}

	emb := fakeEmbedder{dim: 32}
	first, err := BuildVectors(context.Background(), s, emb, "fake", VectorBudget{MaxChunks: 1}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if first.Embedded == 0 || first.Embedded >= total {
		t.Fatalf("first pass embedded %d of %d, want a partial pass", first.Embedded, total)
	}
	if first.Remaining != total-first.Embedded {
		t.Fatalf("remaining %d, want %d", first.Remaining, total-first.Embedded)
	}
	if s.VectorsComplete() {
		t.Fatal("a partial backlog must not report a complete vector index")
	}
	// Partial coverage is still usable: semantic search must not be switched off
	// repo-wide just because the backlog has not drained.
	if !s.VectorsReady() {
		t.Fatal("partially embedded index reported as unusable")
	}

	embedded := first.Embedded
	for range 100 {
		pass, err := BuildVectors(context.Background(), s, emb, "fake", VectorBudget{MaxChunks: 1}, nil)
		if err != nil {
			t.Fatal(err)
		}
		embedded += pass.Embedded
		if pass.Remaining == 0 {
			break
		}
	}
	if embedded != total {
		t.Fatalf("resumed passes embedded %d in total, want %d (work was discarded between passes)", embedded, total)
	}
	if !s.VectorsComplete() {
		t.Fatal("drained backlog did not mark the vector index complete")
	}
}

func TestBuildVectorsResumesAfterBatchError(t *testing.T) {
	s, err := store.Open(filepath.Join(t.TempDir(), "i.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	id, err := s.UpsertFile(store.File{RelPath: "large.go", Lang: "go"})
	if err != nil {
		t.Fatal(err)
	}
	chunks := make([]store.Chunk, embedBatch+3)
	for i := range chunks {
		chunks[i] = store.Chunk{StartLine: i + 1, EndLine: i + 1, Text: "func Example() {}"}
	}
	if err := s.ReplaceFileGraph(id, nil, nil, nil, chunks); err != nil {
		t.Fatal(err)
	}
	partial, err := BuildVectors(context.Background(), s, &failSecondBatch{}, "fake", VectorBudget{}, nil)
	if err == nil || partial.Embedded != embedBatch || partial.Remaining != 3 || s.VectorsComplete() {
		t.Fatalf("partial=%+v err=%v complete=%v", partial, err, s.VectorsComplete())
	}
	resumed, err := BuildVectors(context.Background(), s, fakeEmbedder{dim: 32}, "fake", VectorBudget{}, nil)
	if err != nil || resumed.Embedded != 3 || resumed.Remaining != 0 || !s.VectorsComplete() {
		t.Fatalf("resumed=%+v err=%v complete=%v", resumed, err, s.VectorsComplete())
	}
}

func TestBuildVectorsModelChangeReportsRebuildProgress(t *testing.T) {
	s, err := store.Open(filepath.Join(t.TempDir(), "i.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := Index(s, filepath.Join("..", "..", "testdata", "sample-config"), nil); err != nil {
		t.Fatal(err)
	}
	total, err := s.CountChunksWithoutVectors()
	if err != nil || total < 2 {
		t.Fatalf("fixture backlog=%d err=%v", total, err)
	}
	if _, err := BuildVectors(context.Background(), s, fakeEmbedder{dim: 32}, "old", VectorBudget{}, nil); err != nil {
		t.Fatal(err)
	}
	var updates []VectorPass
	pass, err := BuildVectors(context.Background(), s, fakeEmbedder{dim: 32}, "new", VectorBudget{MaxChunks: 1}, func(update VectorPass) { updates = append(updates, update) })
	if err != nil {
		t.Fatal(err)
	}
	if len(updates) != 1 || updates[0].Remaining != total-1 || pass.Remaining != total-1 {
		t.Fatalf("after model change: updates=%+v pass=%+v total=%d", updates, pass, total)
	}
	failed, err := BuildVectors(context.Background(), s, failingEmbedder{}, "another", VectorBudget{}, nil)
	if err == nil || failed.Remaining != total || s.VectorsComplete() {
		t.Fatalf("failed model change: pass=%+v err=%v complete=%v", failed, err, s.VectorsComplete())
	}
}
