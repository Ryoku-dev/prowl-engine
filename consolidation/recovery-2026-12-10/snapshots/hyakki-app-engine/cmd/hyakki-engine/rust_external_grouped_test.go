package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestWorkerRustGroupedExternalReexports(t *testing.T) {
	for _, tc := range []struct {
		name, exported, caller string
		want                   bool
	}{
		{"grouped", "pub use base::{save as persist};", "use facade::persist as invoke; fn main() { invoke(); }", true},
		{"nested", "pub mod api { pub use base::save as persist; }", "use facade::api::persist as invoke; fn main() { invoke(); }", true},
		{"nested alias shadow", "pub mod api { use other::x as base; pub use base::save as persist; }", "use facade::api::persist as invoke; fn main() { invoke(); }", false},
		{"nested unrelated alias", "pub mod api { use other::x as other_alias; pub use base::save as persist; }", "use facade::api::persist as invoke; fn main() { invoke(); }", true},
		{"nested shadow", "pub mod api { mod base {} pub use base::save as persist; }", "use facade::api::persist as invoke; fn main() { invoke(); }", false},
		{"private module", "mod api { pub use base::save as persist; }", "use facade::api::persist as invoke; fn main() { invoke(); }", false},
		{"glob", "pub use base::*;", "use facade::save as invoke; fn main() { invoke(); }", true},
		{"conditional disabled", "#[cfg(feature=\"x\")] pub use base::{save as persist};", "use facade::persist as invoke; fn main() { invoke(); }", false},
		{"wrong source", "pub use other::{save as persist};", "use facade::persist as invoke; fn main() { invoke(); }", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, state := t.TempDir(), t.TempDir()
			files := map[string]string{
				"Cargo.toml":        "[workspace]\nmembers=[\"base\",\"facade\",\"app\"]\n",
				"base/Cargo.toml":   "[package]\nname=\"base\"\nversion=\"0.1.0\"\nedition=\"2021\"\n",
				"base/src/lib.rs":   "pub fn save() {}",
				"facade/Cargo.toml": "[package]\nname=\"facade\"\nversion=\"0.1.0\"\nedition=\"2021\"\n[dependencies]\nbase={path=\"../base\"}\n",
				"facade/src/lib.rs": tc.exported,
				"app/Cargo.toml":    "[package]\nname=\"app\"\nversion=\"0.1.0\"\nedition=\"2021\"\n[dependencies]\nfacade={path=\"../facade\"}\n",
				"app/src/main.rs":   tc.caller,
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
			for _, site := range got.CallSites {
				if site.File == "app/src/main.rs" {
					found = true
				}
			}
			if found != tc.want {
				t.Fatalf("found %v, want %v: %s", found, tc.want, result.Result)
			}
		})
	}
}
