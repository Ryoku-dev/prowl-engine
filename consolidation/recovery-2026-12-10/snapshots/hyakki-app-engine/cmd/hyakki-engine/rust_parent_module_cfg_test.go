package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestWorkerRustDirectCallsInConditionalModules(t *testing.T) {
	for _, tc := range []struct {
		name     string
		features *[]string
		shared   bool
		want     int
		limited  bool
	}{
		{"disabled", &[]string{}, false, 0, false},
		{"enabled", &[]string{"extra"}, false, 1, false},
		{"unknown", nil, false, 0, true},
		{"shared disabled", &[]string{}, true, 1, false},
		{"shared unknown", nil, true, 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, state := t.TempDir(), t.TempDir()
			files := map[string]string{
				"Cargo.toml":    "[package]\nname = \"sample\"\nversion = \"0.1.0\"\n[features]\nextra = []\n",
				"src/lib.rs":    "pub fn target() {}\n#[cfg(feature = \"extra\")]\nmod client;\n",
				"src/client.rs": "fn run() { target(); }\n",
			}
			if tc.shared {
				files["src/main.rs"] = "mod client;\nfn main() {}\n"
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
			result, err := w.query(context.Background(), request{Root: root, State: state, Operation: "references", Query: "target", CargoFeatures: tc.features})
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
			if len(got.CallSites) != tc.want || got.Limited != tc.limited {
				t.Fatalf("unexpected result: %s", result.Result)
			}
		})
	}
}

func TestWorkerRustUnknownModuleMembershipIsLimited(t *testing.T) {
	for _, tc := range []struct{ name, manifest, lib string }{
		{"macro generated module", "[package]\nname=\"sample\"\nversion=\"0.1.0\"\n", "pub fn target() {}\ncfg_if::cfg_if! { if #[cfg(unix)] { mod client; } }\n"},
		{"invalid manifest", "[package\nname=\"sample\"\n", "pub fn target() {}\nmod client;\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, state := t.TempDir(), t.TempDir()
			files := map[string]string{"Cargo.toml": tc.manifest, "src/lib.rs": tc.lib, "src/client.rs": "fn run() { target(); }\n"}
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
				t.Fatalf("missing limited flag: %s", result.Result)
			}
		})
	}
}
