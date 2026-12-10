package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestWorkerRustPackageLibraryAliasInTargets(t *testing.T) {
	for _, tc := range []struct {
		name, lib, store, caller, libConfig string
		want                                int
	}{
		{"package name", "pub mod store;\n", "pub fn save() {}\n", "use sample_project::store::save as persist;\nfn main() { persist(); }\n", "", 1},
		{"custom lib name", "pub mod store;\n", "pub fn save() {}\n", "use special_name::store::save as persist;\nfn main() { persist(); }\n", "[lib]\nname = \"special_name\"\n", 1},
		{"private module", "mod store;\n", "pub fn save() {}\n", "use sample_project::store::save as persist;\nfn main() { persist(); }\n", "", 0},
		{"private function", "pub mod store;\n", "fn save() {}\n", "use sample_project::store::save as persist;\nfn main() { persist(); }\n", "", 0},
		{"shadowed crate", "pub mod store;\n", "pub fn save() {}\n", "mod sample_project {}\nuse sample_project::store::save as persist;\nfn main() { persist(); }\n", "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, state := t.TempDir(), t.TempDir()
			files := map[string]string{
				"Cargo.toml": "[package]\nname = \"sample-project\"\nversion = \"0.1.0\"\n" + tc.libConfig + "[[example]]\nname = \"demo\"\npath = \"examples/demo.rs\"\n",
				"src/lib.rs": tc.lib, "src/store.rs": tc.store, "examples/demo.rs": tc.caller,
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
			if len(got.CallSites) != tc.want || (tc.want == 1 && got.CallSites[0].File != "examples/demo.rs") {
				t.Fatalf("library alias mismatch: %s", result.Result)
			}
		})
	}
}

func TestWorkerRustUnresolvedExternalImportIsLimited(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	files := map[string]string{
		"Cargo.toml":       "[package]\nname = \"sample\"\nversion = \"0.1.0\"\nedition = \"2021\"\n",
		"src/lib.rs":       "pub mod store;\n",
		"src/store.rs":     "pub fn save() {}\n",
		"examples/demo.rs": "mod sample { pub mod store { pub fn dummy() {} pub use self::dummy as save; } }\nuse sample::store::save as persist;\nfn main() { persist(); }\n",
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
	result, err := w.query(context.Background(), request{Root: root, State: state, Operation: "references", Query: "save", CargoFeatures: &[]string{}})
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Limited   bool `json:"limited"`
		CallSites []struct {
			File string `json:"file"`
		} `json:"call_sites"`
	}
	if err := json.Unmarshal(result.Result, &got); err != nil {
		t.Fatal(err)
	}
	if !got.Limited {
		t.Fatalf("unresolved shadowed library reference reported complete: %s", result.Result)
	}
	for _, call := range got.CallSites {
		if call.File == "examples/demo.rs" {
			t.Fatalf("shadowed local call attributed to library: %s", result.Result)
		}
	}
}
