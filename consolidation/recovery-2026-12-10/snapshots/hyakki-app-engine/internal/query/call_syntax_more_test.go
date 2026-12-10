package query

import (
	"path/filepath"
	"testing"

	"github.com/neur0map/prowl/internal/store"
)

func TestSyntaxCallsRubyKotlinSwift(t *testing.T) {
	for _, tc := range []struct{ file, source string }{
		{"x.rb", "def run\n # save()\n x = 'save()'\n save()\n obj.save()\n save 1\nend\n"},
		{"x.kt", "fun run() {\n // save()\n val x = \"save()\"\n save()\n obj.save()\n save(1)\n}\n"},
		{"x.swift", "func run() {\n // save()\n let x = \"save()\"\n save()\n obj.save()\n save(1)\n}\n"},
	} {
		t.Run(tc.file, func(t *testing.T) {
			got, ok := syntaxCallPositions(tc.file, tc.source, "save", false)
			if !ok || len(got) != 3 || len(got[3]) != 1 || len(got[4]) != 1 || len(got[5]) != 1 {
				t.Fatalf("got %v, checked %v", got, ok)
			}
			direct, ok := syntaxCallPositions(tc.file, tc.source, "save", true)
			if !ok || len(direct) != 2 || len(direct[3]) != 1 || len(direct[5]) != 1 {
				t.Fatalf("direct calls: %v, checked %v", direct, ok)
			}
		})
	}
}

func TestAdditionalLanguageReferenceResults(t *testing.T) {
	for _, tc := range []struct{ file, lang, source string }{
		{"caller.rb", "ruby", "def run\n # save()\n x = 'save()'\n save()\n obj.save()\n save 1\nend"},
		{"caller.kt", "kotlin", "fun run() {\n // save()\n val x = \"save()\"\n save()\n obj.save()\n save(1)\n}"},
		{"caller.swift", "swift", "func run() {\n // save()\n let x = \"save()\"\n save()\n obj.save()\n save(1)\n}"},
		{"caller.dart", "dart", "void run() {\n // save()\n final x = 'save()';\n save();\n obj.save();\n save(1);\n}"},
		{"caller.ex", "elixir", "def run do\n # save()\n x = \"save()\"\n save()\n obj.save()\n save 1\nend"},
	} {
		t.Run(tc.file, func(t *testing.T) {
			s, err := store.Open(filepath.Join(t.TempDir(), "index.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			def, err := s.UpsertFile(store.File{RelPath: "definition." + tc.file, Lang: tc.lang, Hash: "a"})
			if err != nil {
				t.Fatal(err)
			}
			if err = s.ReplaceFileGraph(def, []store.Symbol{{Name: "save", Kind: "function", StartLine: 1, EndLine: 1}}, nil, nil, nil); err != nil {
				t.Fatal(err)
			}
			id, err := s.UpsertFile(store.File{RelPath: tc.file, Lang: tc.lang, Hash: "b"})
			if err != nil {
				t.Fatal(err)
			}
			if err = s.ReplaceFileGraph(id, nil, nil, nil, []store.Chunk{{StartLine: 1, EndLine: 7, Text: tc.source}}); err != nil {
				t.Fatal(err)
			}
			hits, err := s.SymbolsByName("save", 5)
			if err != nil || len(hits) != 1 {
				t.Fatalf("hits %v: %v", hits, err)
			}
			got, err := New(s).FindReferencesPage(hits[0].ID, 0, 10)
			if err != nil {
				t.Fatal(err)
			}
			if len(got.CallSites) != 3 {
				t.Fatalf("sites: %+v", got.CallSites)
			}
			for i, site := range got.CallSites {
				if site.Line != i+4 || site.Evidence != "syntax" {
					t.Fatalf("site: %+v", site)
				}
			}
		})
	}
}
