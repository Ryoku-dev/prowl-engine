package query

import (
	"reflect"
	"testing"
)

func TestRustBinaryGraphModulePathsAndScope(t *testing.T) {
	contents := map[string]string{
		"src/bin/tool.rs":         "mod client;\nmod branch;\nfn main() {}\n",
		"src/bin/client.rs":       "fn run() {}\n",
		"src/bin/branch.rs":       "mod child;\n",
		"src/bin/branch/child.rs": "fn run() {}\n",
		"other/src/bin/other.rs":  "fn main() {}\n",
	}
	var files []string
	for file := range contents {
		files = append(files, file)
	}
	reads := map[string]int{}
	graphs, err := rustBinaryModules(files, "src/bin/branch/child.rs", func(file string) (string, bool, error) {
		reads[file]++
		return contents[file], true, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if reads["other/src/bin/other.rs"] != 0 {
		t.Fatalf("read unrelated project: %v", reads)
	}
	var found bool
	for _, graph := range graphs["src/bin/tool.rs"] {
		if reflect.DeepEqual(graph["src/bin/client.rs"], []string{"client"}) && reflect.DeepEqual(graph["src/bin/branch/child.rs"], []string{"branch", "child"}) {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing crate-root or nested module lookup: %#v", graphs)
	}
}

func TestRustBinaryGraphSkipsAttributedDeclarationsAcrossComments(t *testing.T) {
	contents := map[string]string{
		"src/bin/tool/main.rs":   "mod client;\n#[cfg(feature = \"x\")]\n// retain the attribute\nmod store;\n",
		"src/bin/tool/client.rs": "fn run() {}\n",
		"src/bin/tool/store.rs":  "fn save() {}\n",
	}
	var files []string
	for file := range contents {
		files = append(files, file)
	}
	graphs, err := rustBinaryModules(files, "src/bin/tool/store.rs", func(file string) (string, bool, error) { return contents[file], true, nil })
	if err != nil {
		t.Fatal(err)
	}
	if len(graphs["src/bin/tool/store.rs"]) != 0 {
		t.Fatalf("conditional module linked: %#v", graphs)
	}
	if _, ok := graphs[rustConditionalGraph]; !ok {
		t.Fatal("conditional module did not mark graph limited")
	}
}

func TestRustBinaryGraphTracksSharedModulesPerCrateRoot(t *testing.T) {
	contents := map[string]string{
		"src/bin/a.rs":      "mod client;\nmod store;\nfn main() {}\n",
		"src/bin/b.rs":      "mod client;\nmod store;\nfn main() {}\n",
		"src/bin/client.rs": "fn main() {}\n",
		"src/bin/store.rs":  "fn main() {}\n",
	}
	var files []string
	for file := range contents {
		files = append(files, file)
	}
	graphs, err := rustBinaryModules(files, "src/bin/store.rs", func(file string) (string, bool, error) { return contents[file], true, nil })
	if err != nil {
		t.Fatal(err)
	}
	shared := 0
	for _, graph := range graphs["src/bin/client.rs"] {
		if _, ok := graph["src/bin/store.rs"]; ok {
			shared++
		}
	}
	if shared != 2 {
		t.Fatalf("expected two separate crate graphs, got %d", shared)
	}
}

func TestRustBinaryGraphCustomPathAndNestedModule(t *testing.T) {
	contents := map[string]string{
		"src/bin/tool/main.rs": "#[path = \"../custom.rs\"] mod store;\n",
		"src/bin/custom.rs":    "mod child;\n",
		"src/bin/child.rs":     "fn save() {}\n",
	}
	var files []string
	for file := range contents {
		files = append(files, file)
	}
	graphs, err := rustBinaryModules(files, "src/bin/child.rs", func(file string) (string, bool, error) { return contents[file], true, nil })
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, graph := range graphs["src/bin/tool/main.rs"] {
		if reflect.DeepEqual(graph["src/bin/custom.rs"], []string{"store"}) && reflect.DeepEqual(graph["src/bin/child.rs"], []string{"store", "child"}) {
			found = true
		}
	}
	if !found {
		t.Fatalf("custom path and child module missing: %#v", graphs)
	}
}

func TestRustBinaryGraphRejectsAmbiguousModulePaths(t *testing.T) {
	contents := map[string]string{
		"src/bin/tool/main.rs":   "#[path = \"shared.rs\"] mod first;\n#[path = \"shared.rs\"] mod second;\n",
		"src/bin/tool/shared.rs": "fn save() {}\n",
	}
	var files []string
	for file := range contents {
		files = append(files, file)
	}
	graphs, err := rustBinaryModules(files, "src/bin/tool/shared.rs", func(file string) (string, bool, error) { return contents[file], true, nil })
	if err != nil {
		t.Fatal(err)
	}
	if len(graphs["src/bin/tool/main.rs"]) != 0 {
		t.Fatalf("ambiguous module graph was retained: %#v", graphs)
	}
}

func TestRustBinaryGraphRejectsEscapingPaths(t *testing.T) {
	for _, attr := range []string{`#[path = "/tmp/outside.rs"]`, `#[path = r#"../../../../outside.rs"#]`} {
		t.Run(attr, func(t *testing.T) {
			contents := map[string]string{
				"src/bin/tool/main.rs": attr + " mod store;\n",
				"outside.rs":           "fn save() {}\n",
			}
			files := []string{"src/bin/tool/main.rs", "outside.rs"}
			graphs, err := rustBinaryModules(files, "outside.rs", func(file string) (string, bool, error) { return contents[file], true, nil })
			if err != nil {
				t.Fatal(err)
			}
			if len(graphs["outside.rs"]) != 0 {
				t.Fatalf("outside path linked: %#v", graphs)
			}
		})
	}
}

func TestRustRawPathLiteral(t *testing.T) {
	for _, tc := range []struct {
		literal, want string
		valid         bool
	}{
		{`r"store.rs"`, "store.rs", true},
		{`r##"a"#b.rs"##`, `a"#b.rs`, true},
		{`r#"store.rs"##`, "", false},
		{`r#"a"#b"#`, "", false},
	} {
		got, ok := rustPathLiteral(tc.literal)
		if ok != tc.valid || (ok && got != tc.want) {
			t.Errorf("%s: got %q, %t", tc.literal, got, ok)
		}
	}
}

func TestRustGraphHonorsExplicitTargetsAndDisabledAutobins(t *testing.T) {
	contents := map[string]string{
		"Cargo.toml":   "[package]\nname = \"sample\"\nversion = \"0.1.0\"\nautobins = false\n[lib]\npath = \"code/lib.rs\"\n[[bin]]\nname = \"tool\"\npath = \"code/tool.rs\"\n",
		"code/lib.rs":  "fn save() {}\n",
		"code/tool.rs": "fn main() {}\n",
		"src/lib.rs":   "fn save() {}\n",
		"src/main.rs":  "fn main() {}\n",
	}
	var files []string
	for file := range contents {
		files = append(files, file)
	}
	graphs, err := rustBinaryModules(files, "code/lib.rs", func(file string) (string, bool, error) { return contents[file], true, nil })
	if err != nil {
		t.Fatal(err)
	}
	if len(graphs["code/lib.rs"]) != 1 || len(graphs["code/tool.rs"]) != 1 || len(graphs["src/lib.rs"]) != 0 || len(graphs["src/main.rs"]) != 0 {
		t.Fatalf("unexpected Cargo targets: %#v", graphs)
	}
}

func TestRustLiteralIncludeModule(t *testing.T) {
	contents := map[string]string{"Cargo.toml": "[package]\nname=\"sample\"\nversion=\"0.1.0\"\n", "src/lib.rs": "pub fn target() {}\nstd::include!(\"piece.rs\");\n", "src/piece.rs": "fn run() { target(); }\n"}
	files := []string{"Cargo.toml", "src/lib.rs", "src/piece.rs"}
	graphs, err := rustBinaryModulesWithFeatures(files, "src/piece.rs", func(file string) (string, bool, error) { return contents[file], true, nil }, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := graphs[rustConditionalGraph]; !ok {
		t.Fatalf("unresolved item macro did not mark graph limited: %#v", graphs)
	}
}
