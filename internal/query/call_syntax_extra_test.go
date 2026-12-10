package query

import (
	"path/filepath"
	"testing"

	"github.com/neur0map/prowl/internal/store"
)

func TestSyntaxCallsForAdditionalLanguages(t *testing.T) {
	for _, tc := range []struct{ file, source string }{
		{"x.rs", "fn run() {\n // Save()\n let x = \"Save()\";\n Save();\n obj.Save();\n module::Save();\n}\n"},
		{"x.cpp", "void run() {\n // Save()\n const char *x = \"Save()\";\n Save();\n obj.Save();\n ns::Save();\n}\n"},
		{"x.c", "void run() {\n // Save()\n const char *x = \"Save()\";\n Save();\n obj.Save();\n ns::Save();\n}\n"},
		{"x.java", "class X { void run() {\n // Save()\n String x = \"Save()\";\n Save();\n obj.Save();\n X.Save();\n}}\n"},
		{"x.cs", "class X { void Run() {\n // Save()\n var x = \"Save()\";\n Save();\n obj.Save();\n X.Save();\n}}\n"},
		{"x.php", "<?php function run() {\n // Save()\n $x = 'Save()';\n Save();\n $obj->Save();\n X::Save();\n}\n"},
		{"x.lua", "function run()\n -- Save()\n local x = 'Save()'\n Save()\n obj.Save()\n obj:Save()\n end\n"},
	} {
		t.Run(tc.file, func(t *testing.T) {
			got, ok := syntaxCallPositions(tc.file, tc.source, "Save", false)
			if !ok || len(got) != 3 || len(got[3]) != 1 || len(got[4]) != 1 || len(got[5]) != 1 {
				t.Fatalf("expected three call lines, got %v, syntax=%v", got, ok)
			}
			direct, ok := syntaxCallPositions(tc.file, tc.source, "Save", true)
			if !ok || len(direct) != 1 || len(direct[3]) != 1 {
				t.Fatalf("expected one direct call, got %v, syntax=%v", direct, ok)
			}
		})
	}
}

func TestAdditionalLanguageReferencesRecoverSplitChunks(t *testing.T) {
	for _, tc := range []struct{ file, lang, start, end string }{
		{"caller.c", "cpp", "void run() {", "}"},
		{"caller.rs", "rust", "fn run() {", "}"},
		{"caller.java", "java", "class Caller { void run() {", "}}"},
		{"caller.cs", "csharp", "class Caller { void Run() {", "}}"},
		{"caller.php", "php", "<?php function run() {", "}"},
		{"caller.lua", "lua", "function run()", "end"},
	} {
		t.Run(tc.file, func(t *testing.T) {
			s, err := store.Open(filepath.Join(t.TempDir(), "index.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			def, err := s.UpsertFile(store.File{RelPath: "def." + tc.file, Lang: tc.lang, Hash: "d", Size: 1, MTime: 1})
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
			chunks := []store.Chunk{{StartLine: 1, EndLine: 1, Text: tc.start}, {StartLine: 2, EndLine: 2, Text: "  Save();"}, {StartLine: 3, EndLine: 3, Text: tc.end}}
			if err := s.ReplaceFileGraph(caller, nil, nil, nil, chunks); err != nil {
				t.Fatal(err)
			}
			hits, err := s.SymbolsByName("Save", 5)
			if err != nil || len(hits) != 1 {
				t.Fatalf("symbols: %v %v", hits, err)
			}
			got, err := New(s).FindReferencesPage(hits[0].ID, 0, 10)
			if err != nil {
				t.Fatal(err)
			}
			if len(got.CallSites) != 1 || got.CallSites[0].Line != 2 || got.CallSites[0].Evidence != "syntax" {
				t.Fatalf("split caller: %+v", got.CallSites)
			}
		})
	}
}

func TestAdditionalLanguageGenericCalls(t *testing.T) {
	for _, tc := range []struct{ file, source string }{
		{"x.rs", "fn f() { Save::<i32>(); obj.Save::<i32>(); ns::Save::<i32>(); }"},
		{"x.cpp", "void f() { Save<int>(); obj.Save<int>(); ns::Save<int>(); }"},
		{"x.php", "<?php function f() { Save(); $obj?->Save(); \\A\\Save(); }"},
		{"x.cs", "class X { void F() { Save(); obj?.Save(); X.Save<int>(); } }"},
	} {
		t.Run(tc.file, func(t *testing.T) {
			got, ok := syntaxCallPositions(tc.file, tc.source, "Save", false)
			if !ok || len(got[0]) != 3 {
				t.Fatalf("expected three calls, got %v, syntax=%v", got, ok)
			}
			direct, ok := syntaxCallPositions(tc.file, tc.source, "Save", true)
			if !ok || len(direct[0]) != 1 {
				t.Fatalf("expected one direct call, got %v, syntax=%v", direct, ok)
			}
		})
	}
}
