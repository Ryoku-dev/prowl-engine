package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestWorkerRustWildcardEvidencePagination(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	files := map[string]string{
		"Cargo.toml":    "[package]\nname = \"sample\"\nversion = \"0.1.0\"\n",
		"src/lib.rs":    "pub mod store; mod client;",
		"src/store.rs":  "pub fn save() {}",
		"src/client.rs": "use crate::store::*;\nfn first() { save(); }\nfn second() { save(); }\nfn third() { save(); }\n",
	}
	for name, body := range files {
		filename := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(filename), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filename, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	w := newWorker()
	defer w.close()
	type page struct {
		Generation string `json:"generation"`
		NextCursor string `json:"next_cursor"`
		NextOffset *int   `json:"next_offset"`
		CallSites  []struct {
			File     string `json:"file"`
			Line     int    `json:"line"`
			Evidence string `json:"evidence"`
		} `json:"call_sites"`
	}
	read := func(req request) page {
		t.Helper()
		res, err := w.query(context.Background(), req)
		if err != nil {
			t.Fatal(err)
		}
		var p page
		if err := json.Unmarshal(res.Result, &p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	first := read(request{Root: root, State: state, Operation: "references", Query: "save", CargoFeatures: &[]string{}, ReferenceLimit: 1})
	all := first.CallSites
	cursor, offset := first.NextCursor, first.NextOffset
	for n := 0; offset != nil; n++ {
		if n > 10 || cursor == "" {
			t.Fatal("missing or nonterminating cursor")
		}
		got := read(request{Root: root, State: state, Operation: "references", Query: "save", CargoFeatures: &[]string{}, ReferenceLimit: 1, ReferenceCursor: cursor})
		want := read(request{Root: root, State: state, Operation: "references", Query: "save", CargoFeatures: &[]string{}, ReferenceLimit: 1, ReferenceOffset: *offset, ReferenceGeneration: first.Generation})
		if !reflect.DeepEqual(got.CallSites, want.CallSites) || (got.NextOffset == nil) != (want.NextOffset == nil) {
			t.Fatalf("cursor %+v != offset %+v", got, want)
		}
		all = append(all, got.CallSites...)
		cursor, offset = got.NextCursor, got.NextOffset
	}
	if len(all) != 3 {
		t.Fatalf("got %+v", all)
	}
	for _, site := range all {
		if site.File != "src/client.rs" || site.Evidence != "syntax_alias" {
			t.Fatalf("missing wildcard evidence: %+v", all)
		}
	}
}
