package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestWorkerRustExternalModulesInsideInlineModules(t *testing.T) {
	for _, tc := range []struct {
		name, declaration string
		want              int
	}{
		{"nested", "mod outer { pub mod inner { mod client; mod store; } }", 1},
		{"custom path", "mod outer { pub mod inner { mod client; #[path = \"custom.rs\"] mod store; } }", 1},
		{"unknown condition", "#[cfg(feature = \"optional\")] mod outer { pub mod inner { mod client; mod store; } }", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, state := t.TempDir(), t.TempDir()
			target := "src/outer/inner/store.rs"
			if tc.name == "custom path" {
				target = "src/outer/inner/custom.rs"
			}
			files := map[string]string{
				"Cargo.toml":                "[package]\nname = \"sample\"\nversion = \"0.1.0\"\n",
				"src/lib.rs":                tc.declaration + "\n",
				"src/outer/inner/client.rs": "use crate::outer::inner::store::save as persist;\nfn run() { persist(); }\n",
				target:                      "pub fn save() {}\n",
			}
			for name, content := range files {
				f := filepath.Join(root, name)
				if err := os.MkdirAll(filepath.Dir(f), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(f, []byte(content), 0600); err != nil {
					t.Fatal(err)
				}
			}
			w := newWorker()
			defer w.close()
			result, err := w.query(context.Background(), request{Root: root, State: state, Operation: "references", Query: "save"})
			if err != nil {
				t.Fatal(err)
			}
			var got struct {
				Limited   bool `json:"limited"`
				CallSites []struct {
					File     string `json:"file"`
					Evidence string `json:"evidence"`
				} `json:"call_sites"`
			}
			if err := json.Unmarshal(result.Result, &got); err != nil {
				t.Fatal(err)
			}
			if len(got.CallSites) != tc.want || (tc.want == 1 && (got.CallSites[0].File != "src/outer/inner/client.rs" || got.CallSites[0].Evidence != "syntax_alias")) {
				t.Fatalf("unexpected calls: %s", result.Result)
			}
			if !got.Limited {
				t.Fatalf("inline module limitations were not reported: %s", result.Result)
			}
		})
	}
}

func TestWorkerRustInlineFunctionTarget(t *testing.T) {
	for _, tc := range []struct {
		name, declaration string
		want              int
	}{
		{"inline target", "mod store { pub fn save() {} }", 1},
		{"nested inline target", "mod outer { pub mod store { pub fn save() {} } }", 1},
		{"unknown feature", "#[cfg(feature = \"optional\")] mod store { pub fn save() {} }", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, state := t.TempDir(), t.TempDir()
			importPath := "store"
			if tc.name == "nested inline target" {
				importPath = "outer::store"
			}
			files := map[string]string{
				"Cargo.toml":    "[package]\nname = \"sample\"\nversion = \"0.1.0\"\n",
				"src/lib.rs":    "mod client;\n" + tc.declaration + "\n",
				"src/client.rs": "use crate::" + importPath + "::save as persist;\nfn run() { persist(); }\n",
			}
			for name, content := range files {
				f := filepath.Join(root, name)
				if err := os.MkdirAll(filepath.Dir(f), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(f, []byte(content), 0600); err != nil {
					t.Fatal(err)
				}
			}
			w := newWorker()
			defer w.close()
			result, err := w.query(context.Background(), request{Root: root, State: state, Operation: "references", Query: "save"})
			if err != nil {
				t.Fatal(err)
			}
			var got struct {
				Limited   bool `json:"limited"`
				CallSites []struct {
					File     string `json:"file"`
					Evidence string `json:"evidence"`
				} `json:"call_sites"`
			}
			if err := json.Unmarshal(result.Result, &got); err != nil {
				t.Fatal(err)
			}
			if len(got.CallSites) != tc.want || (tc.want == 1 && (got.CallSites[0].File != "src/client.rs" || got.CallSites[0].Evidence != "syntax_alias")) {
				t.Fatalf("unexpected calls: %s", result.Result)
			}
			if !got.Limited {
				t.Fatalf("inline limitations not reported: %s", result.Result)
			}
		})
	}
}

func TestWorkerRustLibraryInlineFunctionVisibility(t *testing.T) {
	for _, tc := range []struct {
		name, declaration string
		want              int
	}{
		{"public", "pub mod outer { pub mod store { pub fn save() {} } }", 1},
		{"private parent", "mod outer { pub mod store { pub fn save() {} } }", 0},
		{"private child", "pub mod outer { mod store { pub fn save() {} } }", 0},
		{"private function", "pub mod outer { pub mod store { fn save() {} } }", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, state := t.TempDir(), t.TempDir()
			files := map[string]string{"Cargo.toml": "[package]\nname = \"sample\"\nversion = \"0.1.0\"\n", "src/lib.rs": tc.declaration + "\n", "src/main.rs": "use sample::outer::store::save as persist;\nfn main() { persist(); }\n"}
			for name, content := range files {
				f := filepath.Join(root, name)
				if err := os.MkdirAll(filepath.Dir(f), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(f, []byte(content), 0600); err != nil {
					t.Fatal(err)
				}
			}
			w := newWorker()
			defer w.close()
			result, err := w.query(context.Background(), request{Root: root, State: state, Operation: "references", Query: "save"})
			if err != nil {
				t.Fatal(err)
			}
			var got struct {
				CallSites []struct {
					File     string `json:"file"`
					Evidence string `json:"evidence"`
				} `json:"call_sites"`
			}
			if err := json.Unmarshal(result.Result, &got); err != nil {
				t.Fatal(err)
			}
			if len(got.CallSites) != tc.want || (tc.want == 1 && (got.CallSites[0].File != "src/main.rs" || got.CallSites[0].Evidence != "syntax_alias")) {
				t.Fatalf("unexpected calls: %s", result.Result)
			}
		})
	}
}

func TestWorkerRustInlineCallerAliasScope(t *testing.T) {
	for _, tc := range []struct {
		name, caller string
		want         int
	}{
		{"inline", "mod client { use crate::store::save as persist; fn run() { persist(); } }", 1},
		{"nested", "mod outer { mod client { use crate::store::save as persist; fn run() { persist(); } } }", 1},
		{"relative", "mod client { use super::store::save as persist; fn run() { persist(); } }", 1},
		{"unknown feature", "#[cfg(feature=\"optional\")] mod client { use crate::store::save as persist; fn run() { persist(); } }", 0},
		{"root alias out of scope", "use crate::store::save as persist; mod client { fn run() { persist(); } }", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, state := t.TempDir(), t.TempDir()
			files := map[string]string{"Cargo.toml": "[package]\nname = \"sample\"\nversion = \"0.1.0\"\n", "src/lib.rs": "mod store;\n" + tc.caller + "\n", "src/store.rs": "pub fn save() {}\n"}
			for name, content := range files {
				f := filepath.Join(root, name)
				if err := os.MkdirAll(filepath.Dir(f), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(f, []byte(content), 0600); err != nil {
					t.Fatal(err)
				}
			}
			w := newWorker()
			defer w.close()
			result, err := w.query(context.Background(), request{Root: root, State: state, Operation: "references", Query: "save"})
			if err != nil {
				t.Fatal(err)
			}
			var got struct {
				CallSites []struct {
					File     string `json:"file"`
					Evidence string `json:"evidence"`
				} `json:"call_sites"`
			}
			if err := json.Unmarshal(result.Result, &got); err != nil {
				t.Fatal(err)
			}
			if len(got.CallSites) != tc.want || (tc.want == 1 && (got.CallSites[0].File != "src/lib.rs" || got.CallSites[0].Evidence != "syntax_alias")) {
				t.Fatalf("unexpected calls: %s", result.Result)
			}
		})
	}
}
