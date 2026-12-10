package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestWorkerRustCustomDependencyLibraryName(t *testing.T) {
	for _, tc := range []struct{ name, dependency, caller string }{
		{"library name", `pkg = { path = "../pkg" }`, "real_lib"},
		{"dependency rename", `alias = { package = "pkg", path = "../pkg" }`, "alias"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, state := t.TempDir(), t.TempDir()
			files := map[string]string{
				"Cargo.toml":      "[workspace]\nmembers = [\"pkg\", \"app\"]\n",
				"pkg/Cargo.toml":  "[package]\nname = \"pkg\"\nversion = \"0.1.0\"\n[lib]\nname = \"real_lib\"\n",
				"pkg/src/lib.rs":  "pub fn save() {}\n",
				"app/Cargo.toml":  "[package]\nname = \"app\"\nversion = \"0.1.0\"\n[dependencies]\n" + tc.dependency + "\n",
				"app/src/main.rs": "use " + tc.caller + "::save as persist;\nfn main() { persist(); }\n",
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
			for _, call := range got.CallSites {
				if call.File == "app/src/main.rs" {
					return
				}
			}
			t.Fatalf("dependency call not found: %s", result.Result)
		})
	}
}
