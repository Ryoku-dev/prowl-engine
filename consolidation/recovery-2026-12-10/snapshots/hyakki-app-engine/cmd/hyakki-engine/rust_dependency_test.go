package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorkerRustPathDependencyAliases(t *testing.T) {
	for _, tc := range []struct {
		name, dependency, caller string
		want                     bool
	}{
		{"path", `corelib = { path = "../corelib" }`, "use corelib::store::save as persist;\nfn run() { persist(); }\n", true},
		{"renamed", `renamed = { package = "corelib", path = "../corelib" }`, "use renamed::store::save as persist;\nfn run() { persist(); }\n", true},
		{"workspace inherited", `corelib = { workspace = true }`, "use corelib::store::save as persist;\nfn run() { persist(); }\n", true},
		{"target enabled", ``, "use corelib::store::save as persist;\nfn run() { persist(); }\n", true},
		{"target disabled", ``, "use corelib::store::save as persist;\nfn run() { persist(); }\n", false},
		{"target-specific", ``, "use corelib::store::save as persist;\nfn run() { persist(); }\n", false},
		{"optional enabled", `corelib = { path = "../corelib", optional = true }`, "use corelib::store::save as persist;\nfn run() { persist(); }\n", true},
		{"optional disabled", `corelib = { path = "../corelib", optional = true }`, "use corelib::store::save as persist;\nfn run() { persist(); }\n", false},
		{"optional", `corelib = { path = "../corelib", optional = true }`, "use corelib::store::save as persist;\nfn run() { persist(); }\n", false},
		{"inherited optional", `corelib = { workspace = true, optional = true }`, "use corelib::store::save as persist;\nfn run() { persist(); }\n", false},
		{"unrelated", `corelib = { path = "../other" }`, "use corelib::store::save as persist;\nfn run() { persist(); }\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, state := t.TempDir(), t.TempDir()
			files := map[string]string{
				"Cargo.toml":           "[workspace]\nmembers = [\"corelib\", \"app\"]\n[workspace.dependencies]\ncorelib = { path = \"corelib\" }\n",
				"corelib/Cargo.toml":   "[package]\nname = \"corelib\"\nversion = \"0.1.0\"\n",
				"corelib/src/lib.rs":   "pub mod store;\n",
				"corelib/src/store.rs": "pub fn save() {}\n",
				"app/Cargo.toml":       "[package]\nname = \"app\"\nversion = \"0.1.0\"\n[dependencies]\n" + tc.dependency + "\n",
				"app/src/main.rs":      tc.caller,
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
			if strings.HasPrefix(tc.name, "target") {
				filename := filepath.Join(root, "app/Cargo.toml")
				f, err := os.OpenFile(filename, os.O_APPEND|os.O_WRONLY, 0600)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := f.WriteString("[target.'cfg(unix)'.dependencies]\ncorelib = { path = \"../corelib\" }\n"); err != nil {
					t.Fatal(err)
				}
				if err := f.Close(); err != nil {
					t.Fatal(err)
				}
			}
			w := newWorker()
			defer w.close()
			req := request{Root: root, State: state, Operation: "references", Query: "save", CargoFeatures: &[]string{}}
			if tc.name == "optional enabled" || tc.name == "optional disabled" {
				enabled := []string{}
				if tc.name == "optional enabled" {
					enabled = []string{"corelib"}
				}
				req.CargoFeatures = nil
				req.CargoPackageFeatures = map[string][]string{"app/Cargo.toml": enabled, "corelib/Cargo.toml": {}}
			}
			if tc.name == "target enabled" {
				req.RustCfg = &[]string{"unix"}
			}
			if tc.name == "target disabled" {
				req.RustCfg = &[]string{}
			}
			result, err := w.query(context.Background(), req)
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
			found := false
			for _, c := range got.CallSites {
				if c.File == "app/src/main.rs" {
					found = true
				}
			}
			if (tc.name == "optional" || tc.name == "inherited optional" || tc.name == "target-specific") && !got.Limited {
				t.Fatalf("unresolved optional dependency should be limited: %s", result.Result)
			}
			if found != tc.want {
				t.Fatalf("found dependency call %v, want %v: %s", found, tc.want, result.Result)
			}
		})
	}
}
