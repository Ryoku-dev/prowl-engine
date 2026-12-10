package query

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/neur0map/prowl/internal/store"
)

type malformedOrderInferencer struct{ order []int }

func (m malformedOrderInferencer) Embed(context.Context, []string) ([][]float32, error) {
	return nil, nil
}
func (m malformedOrderInferencer) Generate(context.Context, string) (string, error) { return "", nil }
func (m malformedOrderInferencer) Rerank(context.Context, string, []string) ([]int, error) {
	return m.order, nil
}

func TestSmartSearchRejectsInvalidReranking(t *testing.T) {
	s, err := store.Open(filepath.Join(t.TempDir(), "i.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, file := range []string{"first.go", "second.go"} {
		id, err := s.UpsertFile(store.File{RelPath: file, Lang: "go", Hash: file, Size: 1, MTime: 1})
		if err != nil {
			t.Fatal(err)
		}
		if err := s.ReplaceFileGraph(id, nil, nil, nil, []store.Chunk{{StartLine: 1, EndLine: 1, Text: "identify banana value"}}); err != nil {
			t.Fatal(err)
		}
	}
	for _, order := range [][]int{{0, 5}, {-1, 0}, {0, 0}} {
		result, err := NewWithAssist(s, malformedOrderInferencer{order}).SmartSearch(context.Background(), "banana")
		if err != nil {
			t.Fatal(err)
		}
		if len(result.Matches) != 2 || result.Matches[0].File == result.Matches[1].File {
			t.Fatalf("order %v returned %+v", order, result.Matches)
		}
	}
}
