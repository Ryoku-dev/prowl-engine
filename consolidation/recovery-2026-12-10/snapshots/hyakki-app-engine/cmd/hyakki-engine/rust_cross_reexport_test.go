package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestWorkerRustCrossCrateReexport(t *testing.T) {
	for _, tc := range []struct {
		name, export, dependency string
		want                     bool
	}{
		{"path dependency", "pub use base::save as persist;", `base = { path = "../base" }`, true},
		{"renamed dependency", "pub use renamed::save as persist;", `renamed = { package = "base", path = "../base" }`, true},
		{"wrong dependency", "pub use other::save as persist;", `base = { path = "../base" }`, false},
		{"shadowed", "mod base {} pub use base::save as persist;", `base = { path = "../base" }`, false},
		{"crate local", "mod base {} pub use crate::base::save as persist;", `base = { path = "../base" }`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, state := t.TempDir(), t.TempDir()
			files := map[string]string{
				"Cargo.toml":        "[workspace]\nmembers=[\"base\",\"facade\",\"app\"]\n",
				"base/Cargo.toml":   "[package]\nname=\"base\"\nversion=\"0.1.0\"\nedition=\"2021\"\n",
				"base/src/lib.rs":   "pub fn save() {}\n",
				"facade/Cargo.toml": "[package]\nname=\"facade\"\nversion=\"0.1.0\"\nedition=\"2021\"\n[dependencies]\n" + tc.dependency + "\n",
				"facade/src/lib.rs": tc.export,
				"app/Cargo.toml":    "[package]\nname=\"app\"\nversion=\"0.1.0\"\nedition=\"2021\"\n[dependencies]\nfacade={path=\"../facade\"}\n",
				"app/src/main.rs":   "use facade::persist as invoke; fn main() { invoke(); }\n",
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
			result, err := w.query(context.Background(), request{Root: root, State: state, Operation: "references", Query: "save", CargoPackageFeatures: map[string][]string{"base/Cargo.toml": {}, "facade/Cargo.toml": {}, "app/Cargo.toml": {}}})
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
				if call.File == "app/src/main.rs" {
					found = true
				}
			}
			if found != tc.want {
				t.Fatalf("found %v, want %v: %s", found, tc.want, result.Result)
			}
		})
	}
}
