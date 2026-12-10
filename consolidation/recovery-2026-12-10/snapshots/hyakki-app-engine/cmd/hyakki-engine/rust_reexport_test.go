package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorkerRustReexportCalls(t *testing.T) {
	for _, tc := range []struct {
		name, lib, client string
		want              int
	}{
		{"direct", "mod store; pub use crate::store::save as persist; mod client;", "use crate::persist as invoke; fn run() { invoke(); }", 1},
		{"unqualified root", "mod store; pub use store::save as persist; mod client;", "use crate::persist as invoke; fn run() { invoke(); }", 1},
		{"unqualified wrong module", "mod store; mod other; pub use other::save as persist; mod client;", "use crate::persist as invoke; fn run() { invoke(); }", 0},
		{"chain", "mod store; pub use crate::store::save as persist; pub use crate::persist as expose; mod client;", "use crate::expose as invoke; fn run() { invoke(); }", 1},
		{"wildcard import", "pub mod store; mod client;", "use crate::store::*; fn run() { save(); }", 1},
		{"wildcard import other", "pub mod store; mod other; mod client;", "use crate::other::*; fn run() { save(); }", 0},
		{"wildcard import ambiguous", "pub mod store; mod other; mod client;", "use crate::store::*; use crate::other::*; fn run() { save(); }", 0},
		{"wildcard import disabled", "pub mod store; mod client;", "#[cfg(feature = \"x\")] use crate::store::*; fn run() { save(); }", 0},
		{"wildcard import shadowed", "pub mod store; mod client;", "use crate::store::*; fn run(save: fn()) { save(); }", 0},
		{"glob chain", "mod store; pub use crate::store::*; pub use crate::save as persist; mod client;", "use crate::persist as invoke; fn run() { invoke(); }", 1},
		{"module alias", "pub mod store; pub use crate::store as api; mod client;", "use crate::api::save as invoke; fn run() { invoke(); }", 1},
		{"glob wrong source", "mod store; mod other; pub use crate::other::*; pub use crate::save as persist; mod client;", "use crate::persist as invoke; fn run() { invoke(); }", 0},
		{"glob conflict", "mod store; mod other; pub use crate::store::*; pub use crate::other::*; pub use crate::save as persist; mod client;", "use crate::persist as invoke; fn run() { invoke(); }", 0},
		{"glob shadowed", "mod store; mod other; pub use crate::store::*; pub use crate::other::save; pub use crate::save as persist; mod client;", "use crate::persist as invoke; fn run() { invoke(); }", 0},
		{"inline export", "mod store; pub mod api { pub use crate::store::save as persist; } mod client;", "use crate::api::persist as invoke; fn run() { invoke(); }", 1},
		{"wrong source", "mod store; mod other; pub use crate::other::save as persist; mod client;", "use crate::persist as invoke; fn run() { invoke(); }", 0},
		{"disabled", "mod store; #[cfg(feature = \"x\")] pub use crate::store::save as persist; mod client;", "use crate::persist as invoke; fn run() { invoke(); }", 0},
		{"shadowed", "mod store; pub use crate::store::save as persist; mod client;", "use crate::persist as invoke; fn run(invoke: fn()) { invoke(); }", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, state := t.TempDir(), t.TempDir()
			files := map[string]string{"Cargo.toml": "[package]\nname = \"sample\"\nversion = \"0.1.0\"\n", "src/lib.rs": tc.lib, "src/store.rs": "pub fn save() {}", "src/other.rs": "pub fn other() {}", "src/client.rs": tc.client}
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
					File     string `json:"file"`
					Evidence string `json:"evidence"`
				} `json:"call_sites"`
			}
			if err = json.Unmarshal(result.Result, &got); err != nil {
				t.Fatal(err)
			}
			count := 0
			for _, call := range got.CallSites {
				if call.File == "src/client.rs" && (!strings.HasPrefix(tc.name, "wildcard import") || call.Evidence == "syntax_alias") {
					count++
				}
			}
			if count != tc.want {
				t.Fatalf("got %d calls, want %d: %s", count, tc.want, result.Result)
			}
		})
	}
}

func TestWorkerRustExternalReexportCalls(t *testing.T) {
	for _, tc := range []struct {
		name, manifest, store, caller string
		want                          int
	}{
		{"same package", "", "pub fn save() {}", "use sample::persist as invoke; fn main() { invoke(); }", 1},
		{"path dependency", "[dependencies]\nsample = { path = \"../lib\" }\n", "pub fn save() {}", "use sample::persist as invoke; fn main() { invoke(); }", 1},
		{"private function", "", "fn save() {}", "use sample::persist as invoke; fn main() { invoke(); }", 0},
		{"shadowed crate", "", "pub fn save() {}", "mod sample {} use sample::persist as invoke; fn main() { invoke(); }", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, state := t.TempDir(), t.TempDir()
			prefix := ""
			caller := "examples/demo.rs"
			if tc.manifest != "" {
				prefix = "lib/"
				caller = "app/src/main.rs"
			}
			files := map[string]string{prefix + "Cargo.toml": "[package]\nname = \"sample\"\nversion = \"0.1.0\"\n", prefix + "src/lib.rs": "mod store; pub use crate::store::save as persist;", prefix + "src/store.rs": tc.store, caller: tc.caller}
			if tc.manifest != "" {
				files["app/Cargo.toml"] = "[package]\nname = \"consumer\"\nversion = \"0.1.0\"\n" + tc.manifest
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
			if err = json.Unmarshal(result.Result, &got); err != nil {
				t.Fatal(err)
			}
			count := 0
			for _, call := range got.CallSites {
				if call.File == caller {
					count++
				}
			}
			if count != tc.want {
				t.Fatalf("got %d calls, want %d: %s", count, tc.want, result.Result)
			}
		})
	}
}

func TestWorkerRustExternalNestedReexport(t *testing.T) {
	for _, tc := range []struct {
		name, visibility string
		want             int
	}{{"public", "pub ", 1}, {"private", "", 0}} {
		t.Run(tc.name, func(t *testing.T) {
			root, state := t.TempDir(), t.TempDir()
			files := map[string]string{"Cargo.toml": "[package]\nname = \"sample\"\nversion = \"0.1.0\"\n", "src/lib.rs": "mod store; " + tc.visibility + "mod api { pub use crate::store::save as persist; }", "src/store.rs": "pub fn save() {}", "examples/demo.rs": "use sample::api::persist as invoke; fn main() { invoke(); }"}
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
			if err = json.Unmarshal(result.Result, &got); err != nil {
				t.Fatal(err)
			}
			count := 0
			for _, call := range got.CallSites {
				if call.File == "examples/demo.rs" {
					count++
				}
			}
			if count != tc.want {
				t.Fatalf("got %d calls, want %d: %s", count, tc.want, result.Result)
			}
		})
	}
}

func TestWorkerRustGlobNestedVisibility(t *testing.T) {
	for _, tc := range []struct {
		name, visibility string
		want             int
	}{
		{"public", "pub ", 1}, {"private", "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, state := t.TempDir(), t.TempDir()
			files := map[string]string{
				"Cargo.toml":          "[package]\nname = \"sample\"\nversion = \"0.1.0\"\n",
				"src/lib.rs":          "mod store; pub use crate::store::*; pub use crate::nested::save as persist; mod client;",
				"src/store.rs":        tc.visibility + "mod nested;",
				"src/store/nested.rs": "pub fn save() {}",
				"src/client.rs":       "use crate::persist as invoke; fn run() { invoke(); }",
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
			count := 0
			for _, call := range got.CallSites {
				if call.File == "src/client.rs" {
					count++
				}
			}
			if count != tc.want {
				t.Fatalf("got %d calls, want %d: %s", count, tc.want, result.Result)
			}
		})
	}
}
