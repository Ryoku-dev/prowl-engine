package query

import (
	"path/filepath"
	"testing"

	"github.com/neur0map/prowl/internal/store"
)

func TestReferencesUseFullFileSyntaxAcrossChunks(t *testing.T) {
	for _, tc := range []struct {
		name   string
		chunks []store.Chunk
	}{
		{"comment", []store.Chunk{{StartLine: 1, EndLine: 1, Text: "/*"}, {StartLine: 2, EndLine: 2, Text: "Save();"}, {StartLine: 3, EndLine: 4, Text: "*/\nSave();"}}},
		{"template string", []store.Chunk{{StartLine: 1, EndLine: 1, Text: "const value = `"}, {StartLine: 2, EndLine: 2, Text: "Save();"}, {StartLine: 3, EndLine: 4, Text: "`;\nSave();"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, err := store.Open(filepath.Join(t.TempDir(), "index.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			def, err := s.UpsertFile(store.File{RelPath: "def.ts", Lang: "typescript", Hash: "d", Size: 1, MTime: 1})
			if err != nil {
				t.Fatal(err)
			}
			if err = s.ReplaceFileGraph(def, []store.Symbol{{Name: "Save", Kind: "function", StartLine: 1, EndLine: 1}}, nil, nil, []store.Chunk{{StartLine: 1, EndLine: 1, Text: "function Save() {}"}}); err != nil {
				t.Fatal(err)
			}
			caller, err := s.UpsertFile(store.File{RelPath: "caller.ts", Lang: "typescript", Hash: "c", Size: 1, MTime: 1})
			if err != nil {
				t.Fatal(err)
			}
			if err = s.ReplaceFileGraph(caller, nil, nil, nil, tc.chunks); err != nil {
				t.Fatal(err)
			}
			hits, err := s.SymbolsByName("Save", 5)
			if err != nil || len(hits) != 1 {
				t.Fatalf("symbol: %v %v", hits, err)
			}
			out, err := New(s).FindReferences(hits[0].ID)
			if err != nil {
				t.Fatal(err)
			}
			if len(out.CallSites) != 1 || out.CallSites[0].Line != 4 || out.CallSites[0].Evidence != "syntax" {
				t.Fatalf("wrong calls: %+v", out.CallSites)
			}
		})
	}
}
