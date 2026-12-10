package query

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/neur0map/prowl/internal/parse/extract"
	"github.com/neur0map/prowl/internal/store"
)

func TestReferenceAuditImportSplitAcrossChunks(t *testing.T) {
	for _, tc := range []struct {
		name, def, caller, lang string
		source                  string
	}{
		{"typescript", "definition.ts", "caller.ts", "typescript", "import {\n" + strings.Repeat("  // filler\n", 39) + "  Save as persist\n} from './definition';\npersist();"},
		{"python", "definition.py", "caller.py", "python", "from definition import (\n" + strings.Repeat("    # filler\n", 39) + "    Save as persist,\n)\npersist()"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, err := store.Open(filepath.Join(t.TempDir(), "index.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			def, err := s.UpsertFile(store.File{RelPath: tc.def, Lang: tc.lang, Hash: "a", Size: 1, MTime: 1})
			if err != nil {
				t.Fatal(err)
			}
			defText := "export function Save() {}"
			if tc.name == "python" {
				defText = "def Save():\n    pass"
			}
			defEnd := strings.Count(defText, "\n") + 1
			if err := s.ReplaceFileGraph(def, []store.Symbol{{Name: "Save", Kind: "function", StartLine: 1, EndLine: defEnd}}, nil, nil, []store.Chunk{{StartLine: 1, EndLine: defEnd, Text: defText}}); err != nil {
				t.Fatal(err)
			}
			caller, err := s.UpsertFile(store.File{RelPath: tc.caller, Lang: tc.lang, Hash: "b", Size: 1, MTime: 1})
			if err != nil {
				t.Fatal(err)
			}
			ex, ok := extract.For(tc.lang)
			if !ok {
				t.Fatal("extractor missing")
			}
			result, err := ex.Extract([]byte(tc.source))
			if err != nil {
				t.Fatal(err)
			}
			var chunks []store.Chunk
			for _, c := range result.Chunks {
				chunks = append(chunks, store.Chunk{StartLine: c.StartLine, EndLine: c.EndLine, Text: c.Text})
			}
			if len(chunks) < 2 || chunks[0].EndLine != 40 {
				t.Fatalf("expected split at 40: %+v", chunks)
			}
			if err := s.ReplaceFileGraph(caller, nil, nil, nil, chunks); err != nil {
				t.Fatal(err)
			}
			hits, err := s.SymbolsByName("Save", 5)
			if err != nil || len(hits) != 1 {
				t.Fatalf("symbol %v %v", hits, err)
			}
			u, err := New(s).FindReferences(hits[0].ID)
			if err != nil {
				t.Fatal(err)
			}
			for _, site := range u.CallSites {
				if site.File == tc.caller && site.Line == 43 {
					return
				}
			}
			t.Fatalf("split import missed alias call, limited=%v: %+v", u.Limited, u.CallSites)
		})
	}
}

func TestReferenceWildcardExportSplitAcrossChunks(t *testing.T) {
	s, err := store.Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	add := func(file string, syms []store.Symbol, chunks []store.Chunk) {
		t.Helper()
		id, err := s.UpsertFile(store.File{RelPath: file, Lang: "typescript", Hash: file, Size: 1, MTime: 1})
		if err != nil {
			t.Fatal(err)
		}
		if err := s.ReplaceFileGraph(id, syms, nil, nil, chunks); err != nil {
			t.Fatal(err)
		}
	}
	add("definition.ts", []store.Symbol{{Name: "Save", Kind: "function", StartLine: 1, EndLine: 1}}, []store.Chunk{{StartLine: 1, EndLine: 1, Text: "export function Save() {}"}})
	add("barrel.ts", nil, []store.Chunk{{StartLine: 1, EndLine: 1, Text: "export"}, {StartLine: 2, EndLine: 2, Text: "* from './definition';"}})
	add("caller.ts", nil, []store.Chunk{{StartLine: 1, EndLine: 2, Text: "import { Save as persist } from './barrel';\npersist();"}})
	hits, err := s.SymbolsByName("Save", 5)
	if err != nil || len(hits) != 1 {
		t.Fatalf("symbol %v %v", hits, err)
	}
	result, err := New(s).FindReferences(hits[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.CallSites) != 1 || result.CallSites[0].File != "caller.ts" {
		t.Fatalf("wildcard split across chunks missed: %+v", result)
	}
}
