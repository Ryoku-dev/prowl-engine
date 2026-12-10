package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorkerRustAliasReferences(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	files := map[string]string{
		"Cargo.toml":           "[package]\nname = \"sample\"\nversion = \"0.1.0\"\nedition = \"2021\"\n",
		"src/lib.rs":           "mod store;\nmod client;\n",
		"src/store.rs":         "pub fn save() {}\n",
		"src/client/mod.rs":    "mod nested;\nuse super::store::save as persist;\nfn run() { persist(); }\n",
		"src/client/nested.rs": "use super::super::store::save as persist;\nfn run() { persist(); }\n",
	}
	for name, source := range files {
		file := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(source), 0600); err != nil {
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
			Line     int    `json:"line"`
			Evidence string `json:"evidence"`
		} `json:"call_sites"`
	}
	if err := json.Unmarshal(result.Result, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.CallSites) != 2 || got.CallSites[0].File != "src/client/mod.rs" || got.CallSites[0].Line != 3 || got.CallSites[0].Evidence != "syntax_alias" || got.CallSites[1].File != "src/client/nested.rs" || got.CallSites[1].Line != 2 || got.CallSites[1].Evidence != "syntax_alias" {
		t.Fatalf("missing alias: %s", result.Result)
	}
}

func TestWorkerRustSeparateCrateRoots(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	files := map[string]string{
		"Cargo.toml":  "[package]\nname = \"sample\"\nversion = \"0.1.0\"\nedition = \"2021\"\n",
		"src/lib.rs":  "pub fn save() {}\n",
		"src/main.rs": "use crate::save as persist;\nfn main() { persist(); }\n",
	}
	for name, source := range files {
		file := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(source), 0600); err != nil {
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
			File string `json:"file"`
		} `json:"call_sites"`
	}
	if err := json.Unmarshal(result.Result, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.CallSites) != 0 {
		t.Fatalf("separate crate roots were linked: %s", result.Result)
	}
}

func TestWorkerRustBinaryRootAlias(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	file := filepath.Join(root, "src", "bin", "tool.rs")
	if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("use crate::save as persist;\nfn save() {}\nfn main() { persist(); }\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "Cargo.toml"), []byte("[package]\nname = \"sample\"\nversion = \"0.1.0\"\n"), 0600); err != nil {
		t.Fatal(err)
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
			Line     int    `json:"line"`
			Evidence string `json:"evidence"`
		} `json:"call_sites"`
	}
	if err := json.Unmarshal(result.Result, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.CallSites) != 1 || got.CallSites[0].File != "src/bin/tool.rs" || got.CallSites[0].Line != 3 || got.CallSites[0].Evidence != "syntax_alias" {
		t.Fatalf("binary root alias missing: %s", result.Result)
	}
}

func TestWorkerRustBinaryModuleGraph(t *testing.T) {
	for _, tc := range []struct {
		name, declaration string
		want              int
	}{
		{"ordinary", "mod client;\nmod store;\n", 1},
		{"conditional module", "mod client;\n#[cfg(feature = \"special\")]\nmod store;\n", 0},
		{"path attribute", "mod client;\n#[path = \"custom.rs\"]\nmod store;\n", 1},
		{"raw path attribute", "mod client;\n#[path = r##\"custom.rs\"##]\nmod store;\n", 1},
		{"conditional path", "mod client;\n#[cfg(feature = \"special\")]\n#[path = \"store.rs\"]\nmod store;\n", 0},
		{"conditional raw path", "mod client;\n#[cfg(feature = \"special\")]\n#[path = r#\"store.rs\"#]\nmod store;\n", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, state := t.TempDir(), t.TempDir()
			target := "src/bin/tool/store.rs"
			if tc.name == "path attribute" || tc.name == "raw path attribute" {
				target = "src/bin/tool/custom.rs"
			}
			files := map[string]string{
				"Cargo.toml":             "[package]\nname = \"sample\"\nversion = \"0.1.0\"\n",
				"src/bin/tool/main.rs":   tc.declaration + "fn main() {}\n",
				"src/bin/tool/client.rs": "use crate::store::save as persist;\nfn run() { persist(); }\n",
				target:                   "pub fn save() {}\n",
			}
			for name, content := range files {
				file := filepath.Join(root, name)
				if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(file, []byte(content), 0600); err != nil {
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
			if len(got.CallSites) != tc.want || (tc.want == 1 && (got.CallSites[0].File != "src/bin/tool/client.rs" || got.CallSites[0].Evidence != "syntax_alias")) {
				t.Fatalf("unexpected calls: %s", result.Result)
			}
			if strings.HasPrefix(tc.name, "conditional") && !got.Limited {
				t.Fatalf("conditional module not marked limited: %s", result.Result)
			}
		})
	}
}

func TestWorkerRustStandardTargetCustomModule(t *testing.T) {
	for _, rootName := range []string{"lib.rs", "main.rs", "both"} {
		t.Run(rootName, func(t *testing.T) {
			root, state := t.TempDir(), t.TempDir()
			files := map[string]string{
				"Cargo.toml":      "[package]\nname = \"sample\"\nversion = \"0.1.0\"\n",
				"src/" + rootName: "mod client;\n#[path = r#\"custom.rs\"#]\nmod store;\nfn main() {}\n",
				"src/client.rs":   "use crate::store::save as persist;\nfn run() { persist(); }\n",
				"src/custom.rs":   "pub fn save() {}\n",
			}
			if rootName == "both" {
				files["src/lib.rs"] = files["src/both"]
				files["src/main.rs"] = files["src/both"]
				delete(files, "src/both")
			}
			for name, content := range files {
				file := filepath.Join(root, name)
				if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(file, []byte(content), 0600); err != nil {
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
			if len(got.CallSites) != 1 || got.CallSites[0].File != "src/client.rs" || got.CallSites[0].Evidence != "syntax_alias" {
				t.Fatalf("missing custom module alias: %s", result.Result)
			}
		})
	}
}

func TestWorkerRustDoesNotInferAcrossCrateModuleGraphs(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	files := map[string]string{
		"Cargo.toml":    "[package]\nname = \"sample\"\nversion = \"0.1.0\"\n",
		"src/lib.rs":    "mod store;\n",
		"src/main.rs":   "mod client;\nfn main() {}\n",
		"src/store.rs":  "pub fn save() {}\n",
		"src/client.rs": "use crate::store::save as persist;\nfn run() { persist(); }\n",
	}
	for name, content := range files {
		file := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(content), 0600); err != nil {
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
			File string `json:"file"`
		} `json:"call_sites"`
	}
	if err := json.Unmarshal(result.Result, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.CallSites) != 0 {
		t.Fatalf("linked separate crates: %s", result.Result)
	}
}

func TestWorkerRustCargoCustomTargets(t *testing.T) {
	for _, tc := range []struct{ name, manifest, root string }{
		{"library", "[lib]\npath = \"code/root.rs\"\n", "code/root.rs"},
		{"binary", "[[bin]]\nname = \"tool\"\npath = \"code/root.rs\"\n", "code/root.rs"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, state := t.TempDir(), t.TempDir()
			files := map[string]string{
				"Cargo.toml":     "[package]\nname = \"sample\"\nversion = \"0.1.0\"\nedition = \"2021\"\n" + tc.manifest,
				tc.root:          "mod client;\n#[path = \"custom.rs\"] mod store;\nfn main() {}\n",
				"code/client.rs": "use crate::store::save as persist;\nfn run() { persist(); }\n",
				"code/custom.rs": "pub fn save() {}\n",
				"code/other.rs":  "pub fn unrelated() {}\n",
			}
			for name, content := range files {
				file := filepath.Join(root, name)
				if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(file, []byte(content), 0600); err != nil {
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
			if len(got.CallSites) != 1 || got.CallSites[0].File != "code/client.rs" || got.CallSites[0].Evidence != "syntax_alias" {
				t.Fatalf("custom target alias missing: %s", result.Result)
			}
			if tc.name == "library" {
				updated := "[package]\nname = \"sample\"\nversion = \"0.1.0\"\nedition = \"2021\"\n[lib]\npath = \"code/other.rs\"\n"
				if err := os.WriteFile(filepath.Join(root, "Cargo.toml"), []byte(updated), 0600); err != nil {
					t.Fatal(err)
				}
				result, err = w.query(context.Background(), request{Root: root, State: state, Operation: "references", Query: "save"})
				if err != nil {
					t.Fatal(err)
				}
				got.CallSites = nil
				if err := json.Unmarshal(result.Result, &got); err != nil {
					t.Fatal(err)
				}
				if len(got.CallSites) != 0 {
					t.Fatalf("stale manifest target remained linked: %s", result.Result)
				}
			}
		})
	}
}

func TestWorkerRustCargoDistinctCustomTargets(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	files := map[string]string{
		"Cargo.toml":      "[package]\nname = \"sample\"\nversion = \"0.1.0\"\n[lib]\npath = \"code/library.rs\"\n[[bin]]\nname = \"tool\"\npath = \"code/tool.rs\"\n",
		"code/library.rs": "mod store;\n",
		"code/tool.rs":    "mod client;\nfn main() {}\n",
		"code/store.rs":   "pub fn save() {}\n",
		"code/client.rs":  "use crate::store::save as persist;\nfn run() { persist(); }\n",
	}
	for name, content := range files {
		file := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(content), 0600); err != nil {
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
			File string `json:"file"`
		} `json:"call_sites"`
	}
	if err := json.Unmarshal(result.Result, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.CallSites) != 0 {
		t.Fatalf("linked distinct custom targets: %s", result.Result)
	}
}

func TestWorkerRustCargoFeatureGatedTargets(t *testing.T) {
	for _, tc := range []struct{ name, root, target string }{
		{"explicit", "code/root.rs", "path = \"code/root.rs\"\n"},
		{"autodiscovered", "src/bin/tool/main.rs", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, state := t.TempDir(), t.TempDir()
			dir := filepath.Dir(tc.root)
			files := map[string]string{
				"Cargo.toml":                    "[package]\nname = \"sample\"\nversion = \"0.1.0\"\n[features]\nextra = []\n[[bin]]\nname = \"tool\"\n" + tc.target + "required-features = [\"extra\"]\n",
				tc.root:                         "mod client;\nmod store;\nfn main() {}\n",
				filepath.Join(dir, "client.rs"): "use crate::store::save as persist;\nfn run() { persist(); }\n",
				filepath.Join(dir, "store.rs"):  "pub fn save() {}\n",
			}
			for name, content := range files {
				file := filepath.Join(root, name)
				if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(file, []byte(content), 0600); err != nil {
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
					File string `json:"file"`
				} `json:"call_sites"`
			}
			if err := json.Unmarshal(result.Result, &got); err != nil {
				t.Fatal(err)
			}
			if len(got.CallSites) != 0 || !got.Limited {
				t.Fatalf("unresolved feature gate linked: %s", result.Result)
			}
		})
	}
}

func TestWorkerRustKnownCargoFeatures(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	files := map[string]string{
		"Cargo.toml":     "[package]\nname = \"sample\"\nversion = \"0.1.0\"\n[features]\nextra = []\n[[bin]]\nname = \"tool\"\npath = \"code/root.rs\"\nrequired-features = [\"extra\"]\n",
		"code/root.rs":   "mod client;\n#[cfg(all(feature = \"extra\", not(feature = \"block\")))] mod store;\nfn main() {}\n",
		"code/client.rs": "#[cfg(any(feature = \"extra\", feature = \"other\"))]\nuse crate::store::save as persist;\nfn run() { persist(); }\n",
		"code/store.rs":  "pub fn save() {}\n",
	}
	for name, content := range files {
		file := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	w := newWorker()
	defer w.close()
	for _, tc := range []struct {
		name     string
		features *[]string
		want     int
		limited  bool
	}{
		{"unknown", nil, 0, true},
		{"disabled", &[]string{}, 0, false},
		{"enabled", &[]string{"extra"}, 1, false},
		{"blocked", &[]string{"extra", "block"}, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result, err := w.query(context.Background(), request{Root: root, State: state, Operation: "references", Query: "save", CargoFeatures: tc.features})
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
			if len(got.CallSites) != tc.want || got.Limited != tc.limited {
				t.Fatalf("feature context mismatch: %s", result.Result)
			}
		})
	}
}

func TestWorkerRustTargetCfg(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	files := map[string]string{
		"Cargo.toml":    "[package]\nname = \"sample\"\nversion = \"0.1.0\"\n",
		"src/main.rs":   "mod client;\n#[cfg(unix)] mod store;\nfn main() {}\n",
		"src/client.rs": "#[cfg(target_os = \"linux\")]\nuse crate::store::save as persist;\nfn run() { persist(); }\n",
		"src/store.rs":  "pub fn save() {}\n",
	}
	for name, content := range files {
		file := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	w := newWorker()
	defer w.close()
	for _, tc := range []struct {
		name    string
		cfg     *[]string
		want    int
		limited bool
	}{
		{"unknown", nil, 0, true},
		{"empty", &[]string{}, 0, false},
		{"linux", &[]string{"unix", `target_os="linux"`}, 1, false},
		{"windows", &[]string{"windows", `target_os="windows"`}, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result, err := w.query(context.Background(), request{Root: root, State: state, Operation: "references", Query: "save", RustCfg: tc.cfg})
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
			if len(got.CallSites) != tc.want || got.Limited != tc.limited {
				t.Fatalf("target cfg mismatch: %s", result.Result)
			}
		})
	}
}
