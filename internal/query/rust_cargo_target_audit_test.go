package query

import (
	"fmt"
	"testing"
)

func TestRustCargoImplicitFeatureGatedTargets(t *testing.T) {
	for _, kind := range []string{"example", "test", "bench"} {
		for _, nested := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/nested=%v", kind, nested), func(t *testing.T) {
				dir := kind + "s"
				if kind == "bench" {
					dir = "benches"
				}
				root := dir + "/tool.rs"
				if nested {
					root = dir + "/tool/main.rs"
				}
				contents := map[string]string{
					"Cargo.toml":      fmt.Sprintf("[package]\nname = \"sample\"\nversion = \"0.1.0\"\n[features]\nextra = []\n[[%s]]\nname = \"tool\"\nrequired-features = [\"extra\"]\n", kind),
					root:              "mod store;\nfn main() {}\n",
					dir + "/store.rs": "pub fn save() {}\n",
				}
				if nested {
					delete(contents, dir+"/store.rs")
					contents[dir+"/tool/store.rs"] = "pub fn save() {}\n"
				}
				files := make([]string, 0, len(contents))
				for file := range contents {
					files = append(files, file)
				}
				read := func(file string) (string, bool, error) { value, ok := contents[file]; return value, ok, nil }
				enabled, err := rustBinaryModulesWithFeatures(files, root, read, []string{"extra"}, true)
				if err != nil {
					t.Fatal(err)
				}
				if len(enabled[root]) == 0 {
					t.Fatalf("enabled target missing: %#v", enabled)
				}
				disabled, err := rustBinaryModulesWithFeatures(files, root, read, nil, true)
				if err != nil {
					t.Fatal(err)
				}
				if len(disabled[root]) != 0 {
					t.Fatalf("disabled target included: %#v", disabled)
				}
				unknown, err := rustBinaryModulesWithFeatures(files, root, read, nil, false)
				if err != nil {
					t.Fatal(err)
				}
				if _, ok := unknown[rustConditionalGraph]; !ok {
					t.Fatalf("unknown feature selection not marked limited: %#v", unknown)
				}
			})
		}
	}
}

func TestRustCargoAutoDiscoveredTargets(t *testing.T) {
	for _, tc := range []struct{ kind, dir, opt string }{
		{"example", "examples", "autoexamples"},
		{"test", "tests", "autotests"},
		{"bench", "benches", "autobenches"},
	} {
		for _, nested := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/nested=%v", tc.kind, nested), func(t *testing.T) {
				root := tc.dir + "/tool.rs"
				if nested {
					root = tc.dir + "/tool/main.rs"
				}
				contents := map[string]string{
					"Cargo.toml": "[package]\nname = \"sample\"\nversion = \"0.1.0\"\n",
					"src/lib.rs": "pub fn lib() {}\n",
					root:         "fn main() {}\n",
				}
				files := make([]string, 0, len(contents))
				for file := range contents {
					files = append(files, file)
				}
				read := func(file string) (string, bool, error) { value, ok := contents[file]; return value, ok, nil }
				enabled, err := rustBinaryModulesWithFeatures(files, root, read, nil, true)
				if err != nil {
					t.Fatal(err)
				}
				if len(enabled[root]) == 0 {
					t.Fatalf("auto-discovered target missing: %#v", enabled)
				}
				contents["Cargo.toml"] += tc.opt + " = false\n"
				disabled, err := rustBinaryModulesWithFeatures(files, root, read, nil, true)
				if err != nil {
					t.Fatal(err)
				}
				if len(disabled[root]) != 0 {
					t.Fatalf("disabled auto-discovered target included: %#v", disabled)
				}
			})
		}
	}
}
