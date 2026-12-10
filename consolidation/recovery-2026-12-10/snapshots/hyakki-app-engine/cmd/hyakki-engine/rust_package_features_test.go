package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestWorkerCargoWorkspacePackageFeatures(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	files := map[string]string{
		"Cargo.toml":           "[workspace]\nmembers = [\"alpha\", \"beta\"]\nresolver = \"2\"\n",
		"alpha/Cargo.toml":     "[package]\nname = \"alpha\"\nversion = \"0.1.0\"\n[features]\nextra = []\n[[bin]]\nname = \"alpha\"\npath = \"code/root.rs\"\nrequired-features = [\"extra\"]\n",
		"alpha/code/root.rs":   "mod client;\nmod store;\nfn main() {}\n",
		"alpha/code/client.rs": "#[cfg(feature = \"extra\")]\nuse crate::store::save as persist;\nfn run() { persist(); }\n",
		"alpha/code/store.rs":  "pub fn save() {}\n",
		"beta/Cargo.toml":      "[package]\nname = \"beta\"\nversion = \"0.1.0\"\n[features]\nextra = []\n",
		"beta/src/lib.rs":      "pub fn other() {}\n",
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
	var enabledGeneration string
	for _, tc := range []struct {
		name     string
		features map[string][]string
		want     int
	}{
		{"alpha enabled", map[string][]string{"alpha/Cargo.toml": {"extra"}, "beta/Cargo.toml": {}}, 1},
		{"alpha disabled beta enabled", map[string][]string{"alpha/Cargo.toml": {}, "beta/Cargo.toml": {"extra"}}, 0},
		{"alpha unknown", map[string][]string{"beta/Cargo.toml": {"extra"}}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result, err := w.query(context.Background(), request{Root: root, State: state, Operation: "references", Query: "save", CargoPackageFeatures: tc.features})
			if err != nil {
				t.Fatal(err)
			}
			var got struct {
				CallSites  []json.RawMessage `json:"call_sites"`
				Generation string            `json:"generation"`
			}
			if err := json.Unmarshal(result.Result, &got); err != nil {
				t.Fatal(err)
			}
			if len(got.CallSites) != tc.want {
				t.Fatalf("got %s", result.Result)
			}
			if tc.name == "alpha enabled" {
				enabledGeneration = got.Generation
			} else if got.Generation == enabledGeneration {
				t.Fatalf("different feature contexts share generation: %s", result.Result)
			}
		})
	}
}
