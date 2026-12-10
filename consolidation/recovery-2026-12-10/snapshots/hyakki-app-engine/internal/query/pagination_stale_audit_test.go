package query

import (
	"context"
	"github.com/neur0map/prowl/internal/store"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestCursorReferencesDeduplicateOverlappingChunks(t *testing.T) {
	s, err := store.Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	def, err := s.UpsertFile(store.File{RelPath: "def.ts", Lang: "typescript", Hash: "d"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceFileGraph(def, []store.Symbol{{Name: "Save", Kind: "function", StartLine: 1, EndLine: 1}}, nil, nil, []store.Chunk{{StartLine: 1, EndLine: 1, Text: "export function Save() {}"}}); err != nil {
		t.Fatal(err)
	}
	caller, err := s.UpsertFile(store.File{RelPath: "caller.ts", Lang: "typescript", Hash: "c"})
	if err != nil {
		t.Fatal(err)
	}
	chunks := []store.Chunk{
		{StartLine: 1, EndLine: 3, Text: "Save();\nSave();\nSave();"},
		{StartLine: 1, EndLine: 2, Text: "Save();\nSave();"},
		{StartLine: 2, EndLine: 4, Text: "Save();\nSave();\nSave();"},
	}
	if err := s.ReplaceFileGraph(caller, nil, nil, nil, chunks); err != nil {
		t.Fatal(err)
	}
	g, err := s.BeginGeneration(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if err := g.Commit(); err != nil {
		t.Fatal(err)
	}
	q := New(s)
	first, err := q.ReferencesPage("Save", 0, 1)
	if err != nil || first.NextCursor == "" || first.NextOffset == nil {
		t.Fatalf("first %+v %v", first, err)
	}
	all := append([]CallSite(nil), first.CallSites...)
	cursor, offset := first.NextCursor, *first.NextOffset
	for cursor != "" {
		got, err := q.ReferencesPageCursor("Save", cursor, 1)
		if err != nil {
			t.Fatal(err)
		}
		want, err := q.ReferencesPageGeneration("Save", offset, 1, first.Generation)
		if err != nil || !reflect.DeepEqual(got.CallSites, want.CallSites) {
			t.Fatalf("cursor %+v vs offset %+v: %v", got, want, err)
		}
		all = append(all, got.CallSites...)
		cursor = got.NextCursor
		if got.NextOffset != nil {
			offset = *got.NextOffset
		}
	}
	if len(all) != 4 {
		t.Fatalf("expected 4 unique calls, got %+v", all)
	}
}

func TestReferenceDeepOffsetWithManyCallsInOneChunk(t *testing.T) {
	s, err := store.Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	id, err := s.UpsertFile(store.File{RelPath: "definition.ts", Lang: "typescript", Hash: "d"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceFileGraph(id, []store.Symbol{{Name: "Save", Kind: "function", StartLine: 1, EndLine: 1}}, nil, nil, []store.Chunk{{StartLine: 1, EndLine: 1, Text: "export function Save() {}"}}); err != nil {
		t.Fatal(err)
	}
	id, err = s.UpsertFile(store.File{RelPath: "caller.ts", Lang: "typescript", Hash: "c"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceFileGraph(id, nil, nil, nil, []store.Chunk{{StartLine: 1, EndLine: 1, Text: strings.Repeat("Save(); ", 2060)}}); err != nil {
		t.Fatal(err)
	}
	q := New(s)
	first, err := q.ReferencesPage("Save", 0, 1)
	if err != nil || first.Generation == "" {
		t.Fatalf("first page: %+v %v", first, err)
	}
	deep, err := q.ReferencesPageGeneration("Save", 2049, 1, first.Generation)
	if err != nil || len(deep.CallSites) != 1 || deep.CallSites[0].Column != 2049*8+1 {
		t.Fatalf("deep page: %+v %v", deep, err)
	}
}

func TestReferencePaginationBindsCargoFeatures(t *testing.T) {
	s, err := store.Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	id, err := s.UpsertFile(store.File{RelPath: "def.ts", Lang: "typescript", Hash: "d"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceFileGraph(id, []store.Symbol{{Name: "Save", Kind: "function", StartLine: 1, EndLine: 1}}, nil, nil, []store.Chunk{{StartLine: 1, EndLine: 1, Text: "export function Save() {}"}}); err != nil {
		t.Fatal(err)
	}
	id, err = s.UpsertFile(store.File{RelPath: "caller.ts", Lang: "typescript", Hash: "c"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceFileGraph(id, nil, nil, nil, []store.Chunk{{StartLine: 1, EndLine: 1, Text: "Save(); Save();"}}); err != nil {
		t.Fatal(err)
	}
	g, err := s.BeginGeneration(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if err := g.Commit(); err != nil {
		t.Fatal(err)
	}
	q := New(s)
	for _, malformed := range []string{"", " ", ".", "foo.bar", strings.Repeat("a", 8193)} {
		if _, err := q.ReferencesPageCursor("Save", malformed, 1); err == nil {
			t.Fatalf("accepted malformed cursor %q", malformed)
		}
	}
	withFeatures := q.WithCargoFeatures([]string{"b", "a", "a"})
	first, err := withFeatures.ReferencesPage("Save", 0, 1)
	if err != nil || first.NextCursor == "" || first.NextOffset == nil {
		t.Fatalf("first %+v %v", first, err)
	}
	matching, err := q.WithCargoFeatures([]string{"a", "b"}).ReferencesPageCursor("Save", first.NextCursor, 1)
	if err != nil || matching.Stale || len(matching.CallSites) != 1 {
		t.Fatalf("equivalent features %+v %v", matching, err)
	}
	for _, other := range []*Querier{q, q.WithCargoFeatures(nil), q.WithCargoFeatures([]string{"a"})} {
		stale, err := other.ReferencesPageCursor("Save", first.NextCursor, 1)
		if err != nil || !stale.Stale || len(stale.CallSites) != 0 {
			t.Fatalf("cursor should expire across feature contexts %+v %v", stale, err)
		}
		stale, err = other.ReferencesPageGeneration("Save", *first.NextOffset, 1, first.Generation)
		if err != nil || !stale.Stale || len(stale.CallSites) != 0 {
			t.Fatalf("offset should expire across feature contexts %+v %v", stale, err)
		}
	}
}

func TestReferencesPageDetectsIndexChanges(t *testing.T) {
	s, err := store.Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	add := func(name, text string, syms []store.Symbol) {
		t.Helper()
		id, err := s.UpsertFile(store.File{RelPath: name, Lang: "typescript", Hash: text, Size: int64(len(text)), MTime: 1})
		if err != nil {
			t.Fatal(err)
		}
		if err := s.ReplaceFileGraph(id, syms, nil, nil, []store.Chunk{{StartLine: 1, EndLine: 1, Text: text}}); err != nil {
			t.Fatal(err)
		}
	}
	add("definition.ts", "export function Save() {}", []store.Symbol{{Name: "Save", Kind: "function", StartLine: 1, EndLine: 1}})
	add("b.ts", "Save()", nil)
	add("c.ts", "Save()", nil)
	hits, err := s.SymbolsByName("Save", 5)
	if err != nil || len(hits) != 1 {
		t.Fatalf("hits: %v %v", hits, err)
	}
	q := New(s)
	first, err := q.FindReferencesPage(hits[0].ID, 0, 1)
	if err != nil || first.NextOffset == nil {
		t.Fatalf("first: %+v %v", first, err)
	}
	if _, err := q.FindReferencesPage(hits[0].ID, *first.NextOffset, 1); err == nil {
		t.Fatal("continuation without a generation must be rejected")
	}
	if _, err := q.ReferencesPageGeneration("Save", *first.NextOffset, 1, ""); err == nil {
		t.Fatal("named continuation without a generation must be rejected")
	}
	next, err := q.ReferencesPageGeneration("Save", *first.NextOffset, 1, first.Generation)
	if err != nil || next.Stale || len(next.CallSites) != 1 {
		t.Fatalf("valid continuation: %+v %v", next, err)
	}
	g, err := s.BeginGeneration(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	id, err := g.Store.UpsertFile(store.File{RelPath: "a.ts", Lang: "typescript", Hash: "a", Size: 6, MTime: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := g.Store.ReplaceFileGraph(id, nil, nil, nil, []store.Chunk{{StartLine: 1, EndLine: 1, Text: "Save()"}}); err != nil {
		t.Fatal(err)
	}
	if err := g.Commit(); err != nil {
		t.Fatal(err)
	}
	stale, err := q.FindReferencesPageGeneration(hits[0].ID, *first.NextOffset, 1, first.Generation)
	if err != nil || !stale.Stale || len(stale.CallSites) != 0 {
		t.Fatalf("expected stale continuation without results: %+v %v", stale, err)
	}
	stale, err = q.ReferencesPageGeneration("RemovedSymbol", *first.NextOffset, 1, first.Generation)
	if err != nil || !stale.Stale || len(stale.CallSites) != 0 {
		t.Fatalf("stale token should be detected even when the symbol disappeared: %+v %v", stale, err)
	}
}

func TestReferenceColumnMatchesReturnedText(t *testing.T) {
	s, err := store.Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	add := func(name, text string, syms []store.Symbol) {
		t.Helper()
		id, err := s.UpsertFile(store.File{RelPath: name, Lang: "typescript", Hash: text, Size: int64(len(text)), MTime: 1})
		if err != nil {
			t.Fatal(err)
		}
		if err := s.ReplaceFileGraph(id, syms, nil, nil, []store.Chunk{{StartLine: 1, EndLine: 1, Text: text}}); err != nil {
			t.Fatal(err)
		}
	}
	add("def.ts", "export function Save() {}", []store.Symbol{{Name: "Save", Kind: "function", StartLine: 1, EndLine: 1}})
	add("call.ts", "  λ; Save(); Save()", nil)
	hits, err := s.SymbolsByName("Save", 5)
	if err != nil || len(hits) != 1 {
		t.Fatalf("hits: %v %v", hits, err)
	}
	got, err := New(s).FindReferencesPage(hits[0].ID, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.CallSites) != 2 {
		t.Fatalf("calls: %+v", got)
	}
	for _, call := range got.CallSites {
		if call.Column < 1 || call.Column-1+len("Save") > len(call.Text) || call.Text[call.Column-1:call.Column-1+len("Save")] != "Save" {
			t.Fatalf("column %d does not point at Save in returned text %q", call.Column, call.Text)
		}
	}
}

func TestReferenceGenerationBindsRustCfg(t *testing.T) {
	s, err := store.Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	q := New(s)
	linux, err := q.WithRustCfg([]string{`target_os="linux"`, "unix"})
	if err != nil {
		t.Fatal(err)
	}
	reordered, err := q.WithRustCfg([]string{"unix", `target_os = "linux"`, "unix"})
	if err != nil {
		t.Fatal(err)
	}
	empty, err := q.WithRustCfg(nil)
	if err != nil {
		t.Fatal(err)
	}
	variants := []*Querier{q, linux, empty, linux.WithCargoFeatures(nil)}
	seen := map[string]bool{}
	for _, variant := range variants {
		generation, err := variant.referenceGeneration()
		if err != nil {
			t.Fatal(err)
		}
		if seen[generation] {
			t.Fatal("distinct contexts shared a generation")
		}
		seen[generation] = true
	}
	a, _ := linux.referenceGeneration()
	b, _ := reordered.referenceGeneration()
	if a != b {
		t.Fatal("equivalent target contexts differ")
	}
}
