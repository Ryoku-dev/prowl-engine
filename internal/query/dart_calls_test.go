package query

import (
	"path/filepath"
	"testing"

	"github.com/neur0map/prowl/internal/store"
)

func TestDartSyntaxCallPositions(t *testing.T) {
	source := "void run() {\n // save()\n final x = 'save()';\n save();\n obj.save();\n obj.a.save<int>(1);\n thing?.save();\n foo(save());\n}\n"
	got, ok := syntaxCallPositions("caller.dart", source, "save", false)
	if !ok || len(got) != 5 {
		t.Fatalf("calls %v, checked %v", got, ok)
	}
	for _, line := range []int{3, 4, 5, 6, 7} {
		if len(got[line]) != 1 {
			t.Fatalf("line %d: %v", line, got)
		}
	}
	direct, ok := syntaxCallPositions("caller.dart", source, "save", true)
	if !ok || len(direct) != 2 || len(direct[3]) != 1 || len(direct[7]) != 1 {
		t.Fatalf("direct %v, checked %v", direct, ok)
	}
}

func TestDartCascadeCalls(t *testing.T) {
	source := "void run() {\n object..save()..save();\n object..save = callback();\n}\n"
	got, ok := syntaxCallPositions("caller.dart", source, "save", false)
	if !ok || len(got[1]) != 2 || len(got) != 1 {
		t.Fatalf("calls %v, checked %v", got, ok)
	}
	direct, ok := syntaxCallPositions("caller.dart", source, "save", true)
	if !ok || len(direct) != 0 {
		t.Fatalf("direct calls %v, checked %v", direct, ok)
	}
}

func TestIndexedDartCascadeCalls(t *testing.T) {
	s, err := store.Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	definition, err := s.UpsertFile(store.File{RelPath: "definition.dart", Lang: "dart", Hash: "def"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceFileGraph(definition, []store.Symbol{{Name: "save", Kind: "function", StartLine: 1, EndLine: 1}}, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	caller, err := s.UpsertFile(store.File{RelPath: "caller.dart", Lang: "dart", Hash: "call"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceFileGraph(caller, nil, nil, nil, []store.Chunk{{StartLine: 1, EndLine: 1, Text: "void run() { object..save()..save(); }"}}); err != nil {
		t.Fatal(err)
	}
	hits, err := s.SymbolsByName("save", 5)
	if err != nil || len(hits) != 1 {
		t.Fatalf("symbols %v: %v", hits, err)
	}
	result, err := New(s).FindReferencesPage(hits[0].ID, 0, 10)
	if err != nil || len(result.CallSites) != 2 {
		t.Fatalf("sites %+v: %v", result.CallSites, err)
	}
	for _, site := range result.CallSites {
		if site.Evidence != "syntax" {
			t.Fatalf("site %+v", site)
		}
	}
}
