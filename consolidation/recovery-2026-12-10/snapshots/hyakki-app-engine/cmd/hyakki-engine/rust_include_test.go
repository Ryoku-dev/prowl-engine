package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestWorkerRustLiteralIncludeModule(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	files := map[string]string{
		"Cargo.toml":    "[package]\nname=\"sample\"\nversion=\"0.1.0\"\n",
		"src/lib.rs":    "pub fn target() {}\nmod client;\nstd::include!(\"piece.rs\");\n",
		"src/piece.rs":  "fn generated() { target(); }\n",
		"src/client.rs": "fn run() { target(); }\n",
	}
	for name, body := range files {
		f := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(f), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	w := newWorker()
	defer w.close()
	result, err := w.query(context.Background(), request{Root: root, State: state, Operation: "references", Query: "target", CargoFeatures: &[]string{}})
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Limited   bool              `json:"limited"`
		CallSites []json.RawMessage `json:"call_sites"`
	}
	if err := json.Unmarshal(result.Result, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.CallSites) != 1 || !got.Limited {
		t.Fatalf("unexpected result: %s", result.Result)
	}
}

func TestWorkerRustUnknownMacroWithNoDirectCallCandidates(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	files := map[string]string{
		"Cargo.toml":   "[package]\nname=\"sample\"\nversion=\"0.1.0\"\n",
		"src/lib.rs":   "pub fn target() {}\nstd::include!(\"piece.rs\");\n",
		"src/piece.rs": "fn generated() {}\n",
	}
	for name, body := range files {
		f := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(f), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	w := newWorker()
	defer w.close()
	result, err := w.query(context.Background(), request{Root: root, State: state, Operation: "references", Query: "target", CargoFeatures: &[]string{}})
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Limited bool `json:"limited"`
	}
	if err := json.Unmarshal(result.Result, &got); err != nil {
		t.Fatal(err)
	}
	if !got.Limited {
		t.Fatalf("unresolved macro must report limited: %s", result.Result)
	}
}

func TestWorkerRustAliasOnlyCallWithUnknownMacro(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	files := map[string]string{
		"Cargo.toml":    "[package]\nname=\"sample\"\nversion=\"0.1.0\"\n",
		"src/lib.rs":    "pub fn target() {}\nmod client;\nstd::include!(\"piece.rs\");\n",
		"src/client.rs": "use crate::target as renamed;\nfn run() { renamed(); }\n",
		"src/piece.rs":  "fn generated() {}\n",
	}
	for name, body := range files {
		f := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(f), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	w := newWorker()
	defer w.close()
	result, err := w.query(context.Background(), request{Root: root, State: state, Operation: "references", Query: "target", CargoFeatures: &[]string{}})
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Limited   bool `json:"limited"`
		CallSites []struct {
			File string `json:"file"`
			Text string `json:"text"`
		} `json:"call_sites"`
	}
	if err := json.Unmarshal(result.Result, &got); err != nil {
		t.Fatal(err)
	}
	if !got.Limited || len(got.CallSites) != 1 || got.CallSites[0].File != "src/client.rs" {
		t.Fatalf("alias or limitation missing: %s", result.Result)
	}
}

func TestWorkerRustShadowedIncludeDoesNotInventReferences(t *testing.T) {
	for _, tc := range []struct{ name, invocation string }{
		{"unqualified", "macro_rules! include { ($path:literal) => { fn generated() {} } }\ninclude!(\"piece.rs\");\n"},
		{"qualified", "#[macro_export] macro_rules! shadow_include { ($path:literal) => { fn generated() {} } }\nmod std { pub use crate::shadow_include as include; }\nstd::include!(\"piece.rs\");\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, state := t.TempDir(), t.TempDir()
			files := map[string]string{"Cargo.toml": "[package]\nname=\"sample\"\nversion=\"0.1.0\"\n", "src/lib.rs": "pub fn target() {}\n" + tc.invocation, "src/piece.rs": "fn unrelated() { target(); }\n"}
			for name, body := range files {
				f := filepath.Join(root, name)
				if err := os.MkdirAll(filepath.Dir(f), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(f, []byte(body), 0600); err != nil {
					t.Fatal(err)
				}
			}
			w := newWorker()
			defer w.close()
			result, err := w.query(context.Background(), request{Root: root, State: state, Operation: "references", Query: "target", CargoFeatures: &[]string{}})
			if err != nil {
				t.Fatal(err)
			}
			var got struct {
				Limited   bool              `json:"limited"`
				CallSites []json.RawMessage `json:"call_sites"`
			}
			if err := json.Unmarshal(result.Result, &got); err != nil {
				t.Fatal(err)
			}
			if !got.Limited || len(got.CallSites) != 0 {
				t.Fatalf("shadowed macro treated as built-in: %s", result.Result)
			}
		})
	}
}
