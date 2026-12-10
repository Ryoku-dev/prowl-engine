package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestWorkerRustDirectCallsHonorCargoFeatures(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "src"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "Cargo.toml"), []byte("[package]\nname=\"sample\"\nversion=\"0.1.0\"\n[features]\nextra=[]\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "src/lib.rs"), []byte("pub fn target() {}\n#[cfg(feature = \"extra\")]\npub fn enabled() { target(); }\n#[cfg(not(feature = \"extra\"))]\npub fn disabled() { target(); }\n"), 0600); err != nil {
		t.Fatal(err)
	}
	w := newWorker()
	defer w.close()
	for _, tc := range []struct {
		name     string
		features map[string][]string
		line     int
		limited  bool
	}{
		{"disabled", map[string][]string{"Cargo.toml": {}}, 5, false},
		{"enabled", map[string][]string{"Cargo.toml": {"extra"}}, 3, false},
		{"unknown", map[string][]string{}, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result, err := w.query(context.Background(), request{Root: root, State: state, Operation: "references", Query: "target", CargoPackageFeatures: tc.features})
			if err != nil {
				t.Fatal(err)
			}
			var got struct {
				Limited   bool `json:"limited"`
				CallSites []struct {
					Line int `json:"line"`
				} `json:"call_sites"`
			}
			if err := json.Unmarshal(result.Result, &got); err != nil {
				t.Fatal(err)
			}
			if got.Limited != tc.limited || (tc.line == 0 && len(got.CallSites) != 0) || (tc.line != 0 && (len(got.CallSites) != 1 || got.CallSites[0].Line != tc.line)) {
				t.Fatalf("unexpected references: %s", result.Result)
			}
		})
	}
}
