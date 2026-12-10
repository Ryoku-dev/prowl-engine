package query

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neur0map/prowl/internal/store"
)

func TestReferencesUseSyntaxForCommonLanguages(t *testing.T) {
	for _, tc := range []struct{ lang, file, source string }{
		{"go", "caller.go", "package p\nfunc run() {\n // Save() is a comment\n msg := \"Save()\"\n Save()\n _ = msg\n}\n"},
		{"python", "caller.py", "def run():\n    # Save() is a comment\n    msg = 'Save()'\n    Save()\n    return msg\n"},
		{"typescript", "caller.ts", "function run() {\n // Save() is a comment\n const msg = 'Save()';\n Save();\n return msg;\n}\n"},
		{"javascript", "caller.js", "function run() {\n // Save() is a comment\n const msg = 'Save()';\n Save();\n return msg;\n}\n"},
	} {
		t.Run(tc.lang, func(t *testing.T) {
			s, err := store.Open(filepath.Join(t.TempDir(), "index.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			def, err := s.UpsertFile(store.File{RelPath: "definition." + tc.lang, Lang: tc.lang, Hash: "d", Size: 1, MTime: 1})
			if err != nil {
				t.Fatal(err)
			}
			if err := s.ReplaceFileGraph(def, []store.Symbol{{Name: "Save", Kind: "function", StartLine: 1, EndLine: 1}}, nil, nil, nil); err != nil {
				t.Fatal(err)
			}
			caller, err := s.UpsertFile(store.File{RelPath: tc.file, Lang: tc.lang, Hash: "c", Size: 1, MTime: 1})
			if err != nil {
				t.Fatal(err)
			}
			if err := s.ReplaceFileGraph(caller, nil, nil, nil, []store.Chunk{{StartLine: 1, EndLine: strings.Count(tc.source, "\n") + 1, Text: tc.source}}); err != nil {
				t.Fatal(err)
			}
			hits, err := s.SymbolsByName("Save", 5)
			if err != nil || len(hits) != 1 {
				t.Fatalf("symbol: %v %v", hits, err)
			}
			result, err := New(s).FindReferences(hits[0].ID)
			if err != nil {
				t.Fatal(err)
			}
			if len(result.CallSites) != 1 || !strings.Contains(result.CallSites[0].Text, "Save();") && !strings.Contains(result.CallSites[0].Text, "Save()") {
				t.Fatalf("expected only syntax call, got %+v", result.CallSites)
			}
			data, err := json.Marshal(result.CallSites[0])
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(data), `"evidence":"syntax"`) {
				t.Fatalf("expected syntax evidence, got %s", data)
			}
		})
	}
}

func TestSyntaxCallsInIndexedGoFunctionChunk(t *testing.T) {
	lines, ok := syntaxCallLines("caller.go", "func run() {\n // Save()\n service.Save()\n}\n", "Save")
	if !ok || len(lines) != 1 || !lines[2] {
		t.Fatalf("got lines %v, syntax=%v", lines, ok)
	}
}

func TestSyntaxCallLinesFallsBackForIncompleteOrUnsupportedChunks(t *testing.T) {
	for _, tc := range []struct{ file, source string }{
		{"caller.ts", "function run( { Save()"},
		{"caller.sh", "Save()"},
	} {
		if _, ok := syntaxCallLines(tc.file, tc.source, "Save"); ok {
			t.Errorf("%s: expected name fallback", tc.file)
		}
	}
}

func TestSyntaxCallLinesHandlesWrappedCallees(t *testing.T) {
	for _, tc := range []struct{ file, source string }{
		{"x.ts", "function f() { Save<string>(); }"},
		{"x.ts", "function f() { (Save)(); }"},
		{"x.go", "package p\nfunc f() { Save[int]() }"},
		{"x.go", "package p\nfunc f() { (Save)() }"},
		{"x.py", "def f():\n    (Save)()\n"},
	} {
		if lines, ok := syntaxCallLines(tc.file, tc.source, "Save"); !ok || len(lines) == 0 {
			t.Errorf("%s %q: got %v, syntax=%v", tc.file, tc.source, lines, ok)
		}
	}
}

func TestSyntaxCallLinesMemberCallsAndMultiline(t *testing.T) {
	for _, tc := range []struct {
		file, source string
		line         int
	}{
		{"a.go", "package p\nfunc f() { service.Save(\n 1,\n) }", 1},
		{"a.py", "def f():\n    service.Save(\n       1\n    )", 1},
		{"a.js", "function f() {\n service.Save(\n 1\n );\n}", 1},
		{"a.ts", "function f() {\n service.Save<string>(\n 'x'\n );\n}", 1},
		{"a.tsx", "function F() {\n service.Save();\n return <div/>;\n}", 1},
	} {
		if lines, ok := syntaxCallLines(tc.file, tc.source, "Save"); !ok || len(lines) != 1 || !lines[tc.line] {
			t.Errorf("%s got %v syntax=%v", tc.file, lines, ok)
		}
	}
}

func TestReferencesIncludesRecursiveSyntaxCallsAndExplainsEmptyResults(t *testing.T) {
	s, err := store.Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	fid, err := s.UpsertFile(store.File{RelPath: "recursive.ts", Lang: "typescript", Hash: "a", Size: 1, MTime: 1})
	if err != nil {
		t.Fatal(err)
	}
	source := "function Save(n: number) {\n if (n) return Save(n - 1);\n return 0;\n}"
	if err := s.ReplaceFileGraph(fid, []store.Symbol{{Name: "Save", Kind: "function", StartLine: 1, EndLine: 4}, {Name: "Missing", Kind: "function", StartLine: 8, EndLine: 8}}, nil, nil, []store.Chunk{{StartLine: 1, EndLine: 4, Text: source}}); err != nil {
		t.Fatal(err)
	}
	hits, err := s.SymbolsByName("Save", 5)
	if err != nil || len(hits) != 1 {
		t.Fatalf("hits: %v %v", hits, err)
	}
	got, err := New(s).FindReferences(hits[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.CallSites) != 1 || got.CallSites[0].Line != 2 {
		t.Fatalf("recursive call missing: %+v", got)
	}
	missing, err := s.SymbolsByName("Missing", 5)
	if err != nil || len(missing) != 1 {
		t.Fatalf("missing symbol: %v %v", missing, err)
	}
	empty, err := New(s).FindReferences(missing[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if empty.Note == "" {
		t.Fatalf("empty result omitted its limitations: %+v", empty)
	}
}

func TestReferencesReportTruncation(t *testing.T) {
	s, err := store.Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	def, err := s.UpsertFile(store.File{RelPath: "def.ts", Lang: "typescript", Hash: "a", Size: 1, MTime: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceFileGraph(def, []store.Symbol{{Name: "Save", Kind: "function", StartLine: 1, EndLine: 1}}, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	f, err := s.UpsertFile(store.File{RelPath: "calls.ts", Lang: "typescript", Hash: "b", Size: 1, MTime: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceFileGraph(f, nil, nil, nil, []store.Chunk{{StartLine: 1, EndLine: 42, Text: "function run() {\n" + strings.Repeat("Save();\n", 41) + "}"}}); err != nil {
		t.Fatal(err)
	}
	hits, err := s.SymbolsByName("Save", 5)
	if err != nil || len(hits) != 1 {
		t.Fatalf("hits: %v %v", hits, err)
	}
	got, err := New(s).FindReferences(hits[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.CallSites) != 40 || !got.Limited {
		t.Fatalf("expected explicit truncation: %+v", got)
	}
}

func TestReferencesRejectsAmbiguousExactNames(t *testing.T) {
	s, err := store.Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, path := range []string{"a.ts", "b.ts"} {
		id, err := s.UpsertFile(store.File{RelPath: path, Lang: "typescript", Hash: path, Size: 1, MTime: 1})
		if err != nil {
			t.Fatal(err)
		}
		if err := s.ReplaceFileGraph(id, []store.Symbol{{Name: "Save", Kind: "function", StartLine: 1, EndLine: 1}}, nil, nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := New(s).References("Save"); err == nil || !strings.Contains(err.Error(), "ambiguous") {
		t.Fatalf("expected ambiguity error, got %v", err)
	}
}

func TestReferencesFindsImportedTypeScriptAliasAcrossChunks(t *testing.T) {
	s, err := store.Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	def, err := s.UpsertFile(store.File{RelPath: "src/store.ts", Lang: "typescript", Hash: "a", Size: 1, MTime: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceFileGraph(def, []store.Symbol{{Name: "Save", Kind: "function", StartLine: 1, EndLine: 1}}, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	caller, err := s.UpsertFile(store.File{RelPath: "src/client.ts", Lang: "typescript", Hash: "b", Size: 1, MTime: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceFileGraph(caller, nil, nil, nil, []store.Chunk{{StartLine: 1, EndLine: 1, Text: `import { Save as persist } from "./store";`}, {StartLine: 5, EndLine: 5, Text: `function run() { persist(); }`}}); err != nil {
		t.Fatal(err)
	}
	hits, err := s.SymbolsByName("Save", 5)
	if err != nil || len(hits) != 1 {
		t.Fatalf("hits: %v %v", hits, err)
	}
	got, err := New(s).FindReferences(hits[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.CallSites) != 1 || got.CallSites[0].Line != 5 || got.CallSites[0].Evidence != "syntax_alias" {
		t.Fatalf("alias candidate missing: %+v", got)
	}
}

func TestReferencesFindsImportedPythonAliasAcrossChunks(t *testing.T) {
	s, err := store.Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	def, err := s.UpsertFile(store.File{RelPath: "pkg/store.py", Lang: "python", Hash: "a", Size: 1, MTime: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceFileGraph(def, []store.Symbol{{Name: "save", Kind: "function", StartLine: 1, EndLine: 1}}, nil, nil, []store.Chunk{{StartLine: 1, EndLine: 1, Text: "def save(): pass"}}); err != nil {
		t.Fatal(err)
	}
	caller, err := s.UpsertFile(store.File{RelPath: "pkg/client.py", Lang: "python", Hash: "b", Size: 1, MTime: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceFileGraph(caller, nil, nil, nil, []store.Chunk{{StartLine: 1, EndLine: 1, Text: "from .store import save as persist"}, {StartLine: 3, EndLine: 4, Text: "def run():\n    persist()"}}); err != nil {
		t.Fatal(err)
	}
	hits, err := s.SymbolsByName("save", 5)
	if err != nil || len(hits) != 1 {
		t.Fatalf("hits: %v %v", hits, err)
	}
	got, err := New(s).FindReferences(hits[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.CallSites) != 1 || got.CallSites[0].Line != 4 || got.CallSites[0].Evidence != "syntax_alias" {
		t.Fatalf("alias candidate missing: %+v", got)
	}
}

func TestReferencesRecognizesGoPackageImportCandidates(t *testing.T) {
	s, err := store.Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.SetMeta("go_module", "example.com/app"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetMeta("go_modules", `{".":"example.com/app"}`); err != nil {
		t.Fatal(err)
	}
	def, err := s.UpsertFile(store.File{RelPath: "store/service.go", Lang: "go", Hash: "a", Size: 1, MTime: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceFileGraph(def, []store.Symbol{{Name: "Save", Kind: "function", StartLine: 2, EndLine: 2}}, nil, nil, []store.Chunk{{StartLine: 1, EndLine: 2, Text: "package store\nfunc Save() {}"}}); err != nil {
		t.Fatal(err)
	}
	caller, err := s.UpsertFile(store.File{RelPath: "app/main.go", Lang: "go", Hash: "b", Size: 1, MTime: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceFileGraph(caller, nil, nil, nil, []store.Chunk{{StartLine: 1, EndLine: 3, Text: "package app\nimport st \"example.com/app/store\"\nfunc run() { st.Save() }"}}); err != nil {
		t.Fatal(err)
	}
	hits, err := s.SymbolsByName("Save", 5)
	if err != nil || len(hits) != 1 {
		t.Fatalf("hits: %v %v", hits, err)
	}
	got, err := New(s).FindReferences(hits[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.CallSites) != 1 || got.CallSites[0].Evidence != "import_candidate" {
		t.Fatalf("import candidate missing: %+v", got)
	}
}

func TestAliasSearchIsRestrictedToImportingFile(t *testing.T) {
	s, err := store.Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	def, err := s.UpsertFile(store.File{RelPath: "src/store.ts", Lang: "typescript", Hash: "a", Size: 1, MTime: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceFileGraph(def, []store.Symbol{{Name: "Save", Kind: "function", StartLine: 1, EndLine: 1}}, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 60; i++ {
		p := fmt.Sprintf("other%03d.ts", i)
		id, err := s.UpsertFile(store.File{RelPath: p, Lang: "typescript", Hash: p, Size: 1, MTime: 1})
		if err != nil {
			t.Fatal(err)
		}
		if err := s.ReplaceFileGraph(id, nil, nil, nil, []store.Chunk{{StartLine: 1, EndLine: 1, Text: "persist()"}}); err != nil {
			t.Fatal(err)
		}
	}
	caller, err := s.UpsertFile(store.File{RelPath: "src/client.ts", Lang: "typescript", Hash: "b", Size: 1, MTime: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceFileGraph(caller, nil, nil, nil, []store.Chunk{{StartLine: 1, EndLine: 1, Text: `import { Save as persist } from "./store";`}, {StartLine: 5, EndLine: 5, Text: `function run() { persist(); }`}}); err != nil {
		t.Fatal(err)
	}
	hits, err := s.SymbolsByName("Save", 5)
	if err != nil || len(hits) != 1 {
		t.Fatalf("hits: %v %v", hits, err)
	}
	got, err := New(s).FindReferences(hits[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.CallSites) != 1 || got.CallSites[0].File != "src/client.ts" {
		t.Fatalf("alias lost among unrelated files: %+v", got)
	}
}

func TestReferencesIncludeCallsWhenGraphEdgesExist(t *testing.T) {
	s, err := store.Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	def, err := s.UpsertFile(store.File{RelPath: "def.ts", Lang: "typescript", Hash: "d", Size: 1, MTime: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceFileGraph(def, []store.Symbol{{Name: "Save", Kind: "function", StartLine: 1, EndLine: 1}}, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	hits, err := s.SymbolsByName("Save", 5)
	if err != nil || len(hits) != 1 {
		t.Fatalf("symbol: %v %v", hits, err)
	}
	caller, err := s.UpsertFile(store.File{RelPath: "caller.ts", Lang: "typescript", Hash: "c", Size: 1, MTime: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceFileGraph(caller, nil, nil, []store.RawEdge{{Kind: "uses", Raw: "Save", Line: 1}}, []store.Chunk{{StartLine: 1, EndLine: 1, Text: "Save();"}}); err != nil {
		t.Fatal(err)
	}
	edges, err := s.EdgesFromFile(caller, "uses")
	if err != nil || len(edges) != 1 {
		t.Fatalf("edges: %v %v", edges, err)
	}
	if err := s.SetEdgeResolved(edges[0].ID, "symbol", hits[0].ID); err != nil {
		t.Fatal(err)
	}
	got, err := New(s).FindReferences(hits[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Edges) != 1 || len(got.CallSites) != 1 {
		t.Fatalf("expected graph and source evidence: %+v", got)
	}
}

func TestReferencesDistinctCallsOnSameLine(t *testing.T) {
	s, err := store.Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	def, err := s.UpsertFile(store.File{RelPath: "def.ts", Lang: "typescript", Hash: "d", Size: 1, MTime: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceFileGraph(def, []store.Symbol{{Name: "Save", Kind: "function", StartLine: 1, EndLine: 1}}, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	caller, err := s.UpsertFile(store.File{RelPath: "caller.ts", Lang: "typescript", Hash: "c", Size: 1, MTime: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceFileGraph(caller, nil, nil, nil, []store.Chunk{{StartLine: 1, EndLine: 1, Text: "Save(); Save();"}}); err != nil {
		t.Fatal(err)
	}
	hits, err := s.SymbolsByName("Save", 5)
	if err != nil || len(hits) != 1 {
		t.Fatalf("symbol: %v %v", hits, err)
	}
	got, err := New(s).FindReferences(hits[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.CallSites) != 2 {
		t.Fatalf("expected two calls on one line: %+v", got)
	}
	data, err := json.Marshal(got.CallSites)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"column":1`) || !strings.Contains(string(data), `"column":9`) {
		t.Fatalf("expected distinct columns: %s", data)
	}
}

func TestReferencesAtSiteLimitAreNotTruncated(t *testing.T) {
	s, err := store.Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	def, err := s.UpsertFile(store.File{RelPath: "def.ts", Lang: "typescript", Hash: "d", Size: 1, MTime: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceFileGraph(def, []store.Symbol{{Name: "Save", Kind: "function", StartLine: 1, EndLine: 1}}, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	caller, err := s.UpsertFile(store.File{RelPath: "caller.ts", Lang: "typescript", Hash: "c", Size: 1, MTime: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceFileGraph(caller, nil, nil, nil, []store.Chunk{{StartLine: 1, EndLine: 40, Text: strings.TrimSuffix(strings.Repeat("Save();\n", 40), "\n")}}); err != nil {
		t.Fatal(err)
	}
	hits, err := s.SymbolsByName("Save", 5)
	if err != nil || len(hits) != 1 {
		t.Fatalf("symbol: %v %v", hits, err)
	}
	got, err := New(s).FindReferences(hits[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.CallSites) != 40 || got.Limited {
		t.Fatalf("exactly 40 calls should not be truncated: %+v", got)
	}
}

func TestReferencesExcludeShadowedAliasOnSameLine(t *testing.T) {
	s, err := store.Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	def, err := s.UpsertFile(store.File{RelPath: "src/store.ts", Lang: "typescript", Hash: "d", Size: 1, MTime: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceFileGraph(def, []store.Symbol{{Name: "Save", Kind: "function", StartLine: 1, EndLine: 1}}, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	caller, err := s.UpsertFile(store.File{RelPath: "src/client.ts", Lang: "typescript", Hash: "c", Size: 1, MTime: 1})
	if err != nil {
		t.Fatal(err)
	}
	source := "import { Save as persist } from './store';\npersist(); function f(persist: () => void) { persist(); }"
	if err := s.ReplaceFileGraph(caller, nil, nil, nil, []store.Chunk{{StartLine: 1, EndLine: 2, Text: source}}); err != nil {
		t.Fatal(err)
	}
	hits, err := s.SymbolsByName("Save", 5)
	if err != nil || len(hits) != 1 {
		t.Fatalf("symbol: %v %v", hits, err)
	}
	got, err := New(s).FindReferences(hits[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.CallSites) != 1 || got.CallSites[0].Column != 1 || got.CallSites[0].Evidence != "syntax_alias" {
		t.Fatalf("shadowed alias not excluded: %+v", got)
	}
}

func TestGoImportEvidenceIsPerCall(t *testing.T) {
	s, err := store.Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.SetMeta("go_module", "example.com/app"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetMeta("go_modules", `{".":"example.com/app"}`); err != nil {
		t.Fatal(err)
	}
	def, err := s.UpsertFile(store.File{RelPath: "store/service.go", Lang: "go", Hash: "d", Size: 1, MTime: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceFileGraph(def, []store.Symbol{{Name: "Save", Kind: "function", StartLine: 2, EndLine: 2}}, nil, nil, []store.Chunk{{StartLine: 1, EndLine: 2, Text: "package storage\nfunc Save() {}"}}); err != nil {
		t.Fatal(err)
	}
	caller, err := s.UpsertFile(store.File{RelPath: "main.go", Lang: "go", Hash: "c", Size: 1, MTime: 1})
	if err != nil {
		t.Fatal(err)
	}
	source := "package main\nimport \"example.com/app/store\"\nfunc run() { storage.Save(); other.Save() }"
	if err := s.ReplaceFileGraph(caller, nil, nil, nil, []store.Chunk{{StartLine: 1, EndLine: 3, Text: source}}); err != nil {
		t.Fatal(err)
	}
	hits, err := s.SymbolsByName("Save", 5)
	if err != nil || len(hits) != 1 {
		t.Fatalf("symbol: %v %v", hits, err)
	}
	got, err := New(s).FindReferences(hits[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.CallSites) != 2 || got.CallSites[0].Evidence != "import_candidate" || got.CallSites[1].Evidence != "syntax" {
		t.Fatalf("incorrect per-call evidence: %+v", got)
	}
}

func TestReferencesFindAliasBeyondUnrelatedChunks(t *testing.T) {
	s, err := store.Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	def, err := s.UpsertFile(store.File{RelPath: "src/store.ts", Lang: "typescript", Hash: "d", Size: 1, MTime: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceFileGraph(def, []store.Symbol{{Name: "Save", Kind: "function", StartLine: 1, EndLine: 1}}, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 80; i++ {
		f, err := s.UpsertFile(store.File{RelPath: fmt.Sprintf("noise%03d.ts", i), Lang: "typescript", Hash: "n", Size: 1, MTime: 1})
		if err != nil {
			t.Fatal(err)
		}
		if err := s.ReplaceFileGraph(f, nil, nil, nil, []store.Chunk{{StartLine: 1, EndLine: 1, Text: "// Save Save Save Save Save Save Save Save Save Save"}}); err != nil {
			t.Fatal(err)
		}
	}
	caller, err := s.UpsertFile(store.File{RelPath: "src/client.ts", Lang: "typescript", Hash: "c", Size: 1, MTime: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceFileGraph(caller, nil, nil, nil, []store.Chunk{{StartLine: 1, EndLine: 2, Text: "import { Save as persist } from './store';\npersist();"}}); err != nil {
		t.Fatal(err)
	}
	hits, err := s.SymbolsByName("Save", 5)
	if err != nil || len(hits) != 1 {
		t.Fatalf("symbol: %v %v", hits, err)
	}
	got, err := New(s).FindReferences(hits[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.CallSites) != 1 || got.CallSites[0].File != "src/client.ts" {
		t.Fatalf("alias lost behind unrelated chunks: %+v", got)
	}
}

func TestReferencesPaginationScansBeyondInitialChunks(t *testing.T) {
	s, err := store.Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	def, err := s.UpsertFile(store.File{RelPath: "def.ts", Lang: "typescript", Hash: "d", Size: 1, MTime: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceFileGraph(def, []store.Symbol{{Name: "Save", Kind: "function", StartLine: 1, EndLine: 1}}, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 95; i++ {
		f, err := s.UpsertFile(store.File{RelPath: fmt.Sprintf("caller%03d.ts", i), Lang: "typescript", Hash: "c", Size: 1, MTime: 1})
		if err != nil {
			t.Fatal(err)
		}
		if err := s.ReplaceFileGraph(f, nil, nil, nil, []store.Chunk{{StartLine: 1, EndLine: 1, Text: "Save();"}}); err != nil {
			t.Fatal(err)
		}
	}
	hits, err := s.SymbolsByName("Save", 5)
	if err != nil || len(hits) != 1 {
		t.Fatalf("symbol: %v %v", hits, err)
	}
	seen := map[string]bool{}
	offset := 0
	generation := ""
	for page := 0; page < 3; page++ {
		got, err := New(s).FindReferencesPageGeneration(hits[0].ID, offset, 40, generation)
		if err != nil {
			t.Fatal(err)
		}
		for _, call := range got.CallSites {
			if seen[call.File] {
				t.Fatalf("duplicate %s", call.File)
			}
			seen[call.File] = true
		}
		if page < 2 {
			if got.NextOffset == nil || *got.NextOffset != offset+40 {
				t.Fatalf("missing continuation: %+v", got)
			}
			offset = *got.NextOffset
			generation = got.Generation
		} else if got.NextOffset != nil || got.Limited {
			t.Fatalf("last page should be complete: %+v", got)
		}
	}
	if len(seen) != 95 {
		t.Fatalf("got %d calls, want 95", len(seen))
	}
}

func TestReferencesFindNamedReexportsAcrossBarrels(t *testing.T) {
	s, err := store.Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	add := func(file, text string, syms []store.Symbol) {
		t.Helper()
		id, err := s.UpsertFile(store.File{RelPath: file, Lang: "typescript", Hash: file, Size: 1, MTime: 1})
		if err != nil {
			t.Fatal(err)
		}
		if err := s.ReplaceFileGraph(id, syms, nil, nil, []store.Chunk{{StartLine: 1, EndLine: strings.Count(text, "\n") + 1, Text: text}}); err != nil {
			t.Fatal(err)
		}
	}
	add("src/store.ts", "export function Save() {}", []store.Symbol{{Name: "Save", Kind: "function", StartLine: 1, EndLine: 1}})
	add("src/barrel.ts", "export { Save as persist } from './store';", nil)
	add("src/second.ts", "export { persist as commit } from './barrel';", nil)
	add("src/client.ts", "import { commit as perform } from './second';\nperform();", nil)
	hits, err := s.SymbolsByName("Save", 5)
	if err != nil || len(hits) != 1 {
		t.Fatalf("symbol: %v %v", hits, err)
	}
	got, err := New(s).FindReferences(hits[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.CallSites) != 1 || got.CallSites[0].File != "src/client.ts" || got.CallSites[0].Evidence != "syntax_alias" {
		t.Fatalf("re-export call missing: %+v", got)
	}
}

func TestReferencesPythonSameLineShadowing(t *testing.T) {
	s, err := store.Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	def, err := s.UpsertFile(store.File{RelPath: "pkg/store.py", Lang: "python", Hash: "d", Size: 1, MTime: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceFileGraph(def, []store.Symbol{{Name: "save", Kind: "function", StartLine: 1, EndLine: 2}}, nil, nil, []store.Chunk{{StartLine: 1, EndLine: 2, Text: "def save():\n    pass"}}); err != nil {
		t.Fatal(err)
	}
	caller, err := s.UpsertFile(store.File{RelPath: "client.py", Lang: "python", Hash: "c", Size: 1, MTime: 1})
	if err != nil {
		t.Fatal(err)
	}
	source := "from pkg.store import save as persist\npersist(); (lambda persist: persist())(other); persist()"
	if err := s.ReplaceFileGraph(caller, nil, nil, nil, []store.Chunk{{StartLine: 1, EndLine: 2, Text: source}}); err != nil {
		t.Fatal(err)
	}
	hits, err := s.SymbolsByName("save", 5)
	if err != nil || len(hits) != 1 {
		t.Fatalf("symbol: %v %v", hits, err)
	}
	got, err := New(s).FindReferences(hits[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.CallSites) != 2 || got.CallSites[0].Column != 1 || got.CallSites[1].Column != 48 {
		t.Fatalf("shadowed call leaked: %+v", got)
	}
}

func TestReferencesFindWildcardReexports(t *testing.T) {
	s, err := store.Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	add := func(file, text string, syms []store.Symbol) {
		t.Helper()
		id, err := s.UpsertFile(store.File{RelPath: file, Lang: "typescript", Hash: file, Size: 1, MTime: 1})
		if err != nil {
			t.Fatal(err)
		}
		if err := s.ReplaceFileGraph(id, syms, nil, nil, []store.Chunk{{StartLine: 1, EndLine: strings.Count(text, "\n") + 1, Text: text}}); err != nil {
			t.Fatal(err)
		}
	}
	add("src/store.ts", "export function Save() {}", []store.Symbol{{Name: "Save", Kind: "function", StartLine: 1, EndLine: 1}})
	add("src/barrel.ts", "export * from './store';", nil)
	add("src/client.ts", "import { Save as persist } from './barrel';\npersist();", nil)
	hits, err := s.SymbolsByName("Save", 5)
	if err != nil || len(hits) != 1 {
		t.Fatalf("symbol: %v %v", hits, err)
	}
	got, err := New(s).FindReferences(hits[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.CallSites) != 1 || got.CallSites[0].File != "src/client.ts" {
		t.Fatalf("wildcard re-export call missing: %+v", got)
	}
}

func TestReferencesFindPythonUnderscoreAlias(t *testing.T) {
	s, err := store.Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	def, err := s.UpsertFile(store.File{RelPath: "pkg/store.py", Lang: "python", Hash: "d", Size: 1, MTime: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceFileGraph(def, []store.Symbol{{Name: "_", Kind: "function", StartLine: 1, EndLine: 2}}, nil, nil, []store.Chunk{{StartLine: 1, EndLine: 2, Text: "def _():\n    pass"}}); err != nil {
		t.Fatal(err)
	}
	caller, err := s.UpsertFile(store.File{RelPath: "client.py", Lang: "python", Hash: "c", Size: 1, MTime: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceFileGraph(caller, nil, nil, nil, []store.Chunk{{StartLine: 1, EndLine: 2, Text: "from pkg.store import _ as run\nrun()"}}); err != nil {
		t.Fatal(err)
	}
	hits, err := s.SymbolsByName("_", 5)
	if err != nil || len(hits) != 1 {
		t.Fatalf("symbol: %v %v", hits, err)
	}
	got, err := New(s).FindReferences(hits[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.CallSites) != 1 || got.CallSites[0].Evidence != "syntax_alias" {
		t.Fatalf("alias missing: %+v", got)
	}
}

func TestReferencesUseWholeIndexedFileForIncompleteChunks(t *testing.T) {
	s, err := store.Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	def, err := s.UpsertFile(store.File{RelPath: "definition.ts", Lang: "typescript", Hash: "d", Size: 1, MTime: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceFileGraph(def, []store.Symbol{{Name: "Save", Kind: "function", StartLine: 1, EndLine: 1}}, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	caller, err := s.UpsertFile(store.File{RelPath: "caller.ts", Lang: "typescript", Hash: "c", Size: 1, MTime: 1})
	if err != nil {
		t.Fatal(err)
	}
	chunks := []store.Chunk{{StartLine: 1, EndLine: 1, Text: "function run() {"}, {StartLine: 2, EndLine: 4, Text: " if (true) {\n  (Save)();\n  Save<string>();"}, {StartLine: 5, EndLine: 6, Text: " }\n}"}}
	if err := s.ReplaceFileGraph(caller, nil, nil, nil, chunks); err != nil {
		t.Fatal(err)
	}
	hits, err := s.SymbolsByName("Save", 5)
	if err != nil || len(hits) != 1 {
		t.Fatalf("symbol: %v %v", hits, err)
	}
	got, err := New(s).FindReferences(hits[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.CallSites) != 2 || got.CallSites[0].Line != 3 || got.CallSites[1].Line != 4 || got.CallSites[0].Evidence != "syntax" || got.CallSites[1].Evidence != "syntax" {
		t.Fatalf("calls in split function missing: %+v", got)
	}
}
