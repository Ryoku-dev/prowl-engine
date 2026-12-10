package query

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/neur0map/prowl/internal/store"
)

func TestRustAliasCalls(t *testing.T) {
	cases := []struct {
		name, caller, target, source string
		want                         bool
	}{
		{"simple", "src/client.rs", "src/store.rs", "use crate::store::save as persist;\nfn run() { persist(); }", true},
		{"grouped", "src/client.rs", "src/store/mod.rs", "use crate::store::{save as persist, other};\nfn run() { persist(); }", true},
		{"sibling module", "src/client.rs", "src/store.rs", "use super::store::save as persist;\nfn run() { persist(); }", true},
		{"parent module", "src/client/nested.rs", "src/client.rs", "use super::save as persist;\nfn run() { persist(); }", true},
		{"nested sibling", "src/client/nested.rs", "src/store/mod.rs", "use super::super::store::{save as persist};\nfn run() { persist(); }", true},
		{"self child", "src/client/mod.rs", "src/client/store.rs", "use self::store::save as persist;\nfn run() { persist(); }", true},
		{"outside root", "src/client.rs", "src/store.rs", "use super::super::store::save as persist;\nfn run() { persist(); }", false},
		{"relative wrong module", "src/client/nested.rs", "src/store.rs", "use super::store::save as persist;\nfn run() { persist(); }", false},
		{"different crate", "other/src/client.rs", "src/store.rs", "use crate::store::save as persist;\nfn run() { persist(); }", false},
		{"binary cannot import library crate root through crate", "src/main.rs", "src/lib.rs", "use crate::save as persist;\nfn run() { persist(); }", false},
		{"library cannot import binary crate root through crate", "src/lib.rs", "src/main.rs", "use crate::save as persist;\nfn run() { persist(); }", false},
		{"additional binary has separate crate root", "src/bin/tool.rs", "src/store.rs", "use crate::store::save as persist;\nfn run() { persist(); }", false},
		{"additional binary is not a module", "src/client.rs", "src/bin/tool.rs", "use crate::bin::tool::save as persist;\nfn run() { persist(); }", false},
		{"binary root function", "src/bin/tool.rs", "src/bin/tool.rs", "use crate::save as persist;\nfn save() {}\nfn main() { persist(); }", true},
		{"binary directory root function", "src/bin/tool/main.rs", "src/bin/tool/main.rs", "use self::save as persist;\nfn save() {}\nfn main() { persist(); }", true},
		{"binary root cannot cross target", "src/bin/tool.rs", "src/bin/other.rs", "use crate::save as persist;\nfn main() { persist(); }", false},
		{"different module", "src/client.rs", "src/store.rs", "use crate::other::save as persist;\nfn run() { persist(); }", false},
		{"shadowed", "src/client.rs", "src/store.rs", "use crate::store::save as persist;\nfn run(persist: fn()) { persist(); }", false},
		{"conditional import", "src/client.rs", "src/store.rs", "#[cfg(feature = \"a\")]\n// comment\nuse crate::store::save as persist;\nfn run() { persist(); }", false},
		{"conflicting import", "src/client.rs", "src/store.rs", "use crate::store::save as persist;\nuse crate::other::save as persist;\nfn run() { persist(); }", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := rustImportAliasCallPositions(tc.caller, tc.source, tc.target, "save")
			if (len(got) > 0) != tc.want {
				t.Fatalf("got %v", got)
			}
		})
	}
}

func TestReferencesFindsRustAliasInIndexedSource(t *testing.T) {
	s, err := store.Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	add := func(file, text string, symbols []store.Symbol) {
		t.Helper()
		id, err := s.UpsertFile(store.File{RelPath: file, Lang: "rust", Hash: file, Size: 1, MTime: 1})
		if err != nil {
			t.Fatal(err)
		}
		if err = s.ReplaceFileGraph(id, symbols, nil, nil, []store.Chunk{{StartLine: 1, EndLine: strings.Count(text, "\n") + 1, Text: text}}); err != nil {
			t.Fatal(err)
		}
	}
	add("src/store.rs", "pub fn save() {}", []store.Symbol{{Name: "save", Kind: "function", StartLine: 1, EndLine: 1}})
	add("src/client.rs", "use super::store::save as persist;\nfn run() { persist(); }", nil)
	hits, err := s.SymbolsByName("save", 5)
	if err != nil || len(hits) != 1 {
		t.Fatalf("symbols %v %v", hits, err)
	}
	result, err := New(s).FindReferences(hits[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.CallSites) != 1 || result.CallSites[0].File != "src/client.rs" || result.CallSites[0].Line != 2 || result.CallSites[0].Evidence != "syntax_alias" {
		t.Fatalf("alias missing: %+v", result)
	}
}

func TestRustAliasDoesNotEscapeIntoInlineModule(t *testing.T) {
	source := "use crate::store::save as persist;\nmod child { fn run() { persist(); } }\nfn run() { persist(); }\n"
	got := rustImportAliasCallPositionsForModules(source, "save", nil, []string{"store"})
	if got["persist"][1] != nil || got["persist"][2] == nil {
		t.Fatalf("alias escaped its module scope: %#v", got)
	}
}
