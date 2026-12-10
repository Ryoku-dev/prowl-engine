package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestWorkerRustNestedUnqualifiedEdition(t *testing.T) {
	for _, tc := range []struct {
		name, edition, lib string
		want               bool
	}{
		{"modern local", "2021", "pub mod api { pub mod store { pub fn save() {} } pub use store::save as persist; } mod client;", true},
		{"2015 not local", "2015", "pub mod api { pub mod store { pub fn save() {} } pub use store::save as persist; } mod client;", false},
		{"modern wrong module", "2021", "pub mod api { pub mod store { pub fn save() {} } mod other { pub fn unrelated() {} } pub use other::save as persist; } mod client;", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, state := t.TempDir(), t.TempDir()
			files := map[string]string{
				"Cargo.toml":    "[package]\nname=\"sample\"\nversion=\"0.1.0\"\nedition=\"" + tc.edition + "\"\n",
				"src/lib.rs":    tc.lib,
				"src/client.rs": "use crate::api::persist as invoke; fn run() { invoke(); }",
			}
			for name, body := range files {
				file := filepath.Join(root, name)
				if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(file, []byte(body), 0600); err != nil {
					t.Fatal(err)
				}
			}
			w := newWorker()
			defer w.close()
			result, err := w.query(context.Background(), request{Root: root, State: state, Operation: "references", Query: "save", CargoFeatures: &[]string{}})
			if err != nil {
				t.Fatal(err)
			}
			var got struct {
				CallSites []struct {
					File string `json:"file"`
				} `json:"call_sites"`
			}
			if err := json.Unmarshal(result.Result, &got); err != nil {
				t.Fatal(err)
			}
			found := false
			for _, call := range got.CallSites {
				if call.File == "src/client.rs" {
					found = true
				}
			}
			if found != tc.want {
				t.Fatalf("found %v, want %v: %s", found, tc.want, result.Result)
			}
		})
	}
}
