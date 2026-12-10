package index

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neur0map/prowl/internal/assist"
	"github.com/neur0map/prowl/internal/embed"
	"github.com/neur0map/prowl/internal/store"
)

func TestBuildVectorsIndexesCodePotionSuffix(t *testing.T) {
	m, err := embed.Load()
	if err != nil {
		t.Fatal(err)
	}
	s, err := store.Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	id, err := s.UpsertFile(store.File{RelPath: "long.go", Lang: "go", Hash: "1", Size: 1, MTime: 1})
	if err != nil {
		t.Fatal(err)
	}
	text := strings.Repeat("\u00a0\u2003", 1000) + strings.Repeat("hello ", 512) + "\nworld"
	if err := s.ReplaceFileGraph(id, nil, nil, nil, []store.Chunk{{StartLine: 1, EndLine: 2, Text: text}}); err != nil {
		t.Fatal(err)
	}
	pass, err := BuildVectors(context.Background(), s, assist.Composite{Emb: m}, embed.ModelName, VectorBudget{}, nil)
	if err != nil || pass.Embedded != 1 || pass.Remaining != 0 {
		t.Fatalf("pass=%+v err=%v", pass, err)
	}
	vecs, err := m.Embed(context.Background(), []string{"world"})
	if err != nil {
		t.Fatal(err)
	}
	hits, err := s.VectorSearch(vecs[0], 1)
	if err != nil || len(hits) != 1 || !strings.Contains(hits[0].Snippet, "world") || hits[0].EndLine != 2 {
		t.Fatalf("suffix not searchable: hits=%+v err=%v", hits, err)
	}
}

func TestBuildVectorsSkipsUnicodeWhitespace(t *testing.T) {
	for _, usePotion := range []bool{false, true} {
		s, err := store.Open(filepath.Join(t.TempDir(), "index.db"))
		if err != nil {
			t.Fatal(err)
		}
		id, err := s.UpsertFile(store.File{RelPath: "a.go", Lang: "go", Hash: "1", Size: 1, MTime: 1})
		if err != nil {
			t.Fatal(err)
		}
		if err := s.ReplaceFileGraph(id, nil, nil, nil, []store.Chunk{{StartLine: 1, EndLine: 1, Text: "\u00a0\u2003\u3000"}, {StartLine: 2, EndLine: 2, Text: "valid code"}}); err != nil {
			t.Fatal(err)
		}
		var inf assist.Embedder = fakeEmbedder{dim: 32}
		if usePotion {
			m, err := embed.Load()
			if err != nil {
				t.Fatal(err)
			}
			inf = assist.Composite{Emb: m}
		}
		pass, err := BuildVectors(context.Background(), s, inf, "test", VectorBudget{}, nil)
		if err != nil || pass.Embedded != 1 || pass.Remaining != 0 || !s.VectorsComplete() {
			t.Errorf("potion=%v pass=%+v err=%v", usePotion, pass, err)
		}
		s.Close()
	}
}
