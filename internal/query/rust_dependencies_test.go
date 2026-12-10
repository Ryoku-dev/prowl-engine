package query

import "testing"

func TestRustPathDependencyContexts(t *testing.T) {
	for _, tc := range []struct {
		name, section, root string
		features            []string
		known               bool
		cfg                 map[string]bool
		want, limited       bool
	}{
		{"normal", "dependencies", "app/src/main.rs", nil, true, nil, true, false},
		{"dev example", "dev-dependencies", "app/examples/demo.rs", nil, true, nil, true, false},
		{"dev library unknown", "dev-dependencies", "app/src/lib.rs", nil, true, nil, false, true},
		{"build unknown", "build-dependencies", "app/src/lib.rs", nil, true, nil, false, true},
		{"target true", "target.'cfg(unix)'.dependencies", "app/src/main.rs", nil, true, map[string]bool{"unix": true}, true, false},
		{"target false", "target.'cfg(unix)'.dependencies", "app/src/main.rs", nil, true, map[string]bool{}, false, false},
		{"target unknown", "target.'cfg(unix)'.dependencies", "app/src/main.rs", nil, true, nil, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			manifest := "[package]\nname = \"app\"\n[" + tc.section + "]\ncorelib = { path = \"../corelib\" }\n"
			source := func(file string) (string, bool, error) {
				if file == "app/Cargo.toml" {
					return manifest, true, nil
				}
				if file == "corelib/Cargo.toml" {
					return "[package]\nname = \"corelib\"\n", true, nil
				}
				return "", false, nil
			}
			names, limited, err := rustPathDependencyNames("app/Cargo.toml", "corelib/Cargo.toml", tc.root, source, tc.features, tc.known, tc.cfg)
			if err != nil || (len(names) > 0) != tc.want || limited != tc.limited {
				t.Fatalf("names=%v limited=%v err=%v", names, limited, err)
			}
		})
	}
}

func TestRustDependencyCustomLibraryName(t *testing.T) {
	for _, tc := range []struct {
		dependency, target, want string
		limited                  bool
	}{
		{`pkg = { path = "../pkg" }`, "pkg", "real_lib", false},
		{`renamed = { package = "pkg", path = "../pkg" }`, "pkg", "renamed", false},
		{`pkg = { path = "../pkg" }`, "other", "", true},
	} {
		source := func(file string) (string, bool, error) {
			switch file {
			case "app/Cargo.toml":
				return "[dependencies]\n" + tc.dependency, true, nil
			case "pkg/Cargo.toml":
				return "[package]\nname = \"" + tc.target + "\"\n[lib]\nname = \"real_lib\"\n", true, nil
			}
			return "", false, nil
		}
		names, limited, err := rustPathDependencyNames("app/Cargo.toml", "pkg/Cargo.toml", "app/src/main.rs", source, nil, true, nil)
		if err != nil || limited != tc.limited || (tc.want == "" && len(names) != 0) || (tc.want != "" && (len(names) != 1 || names[0] != tc.want)) {
			t.Fatalf("dependency %s: names=%v limited=%v err=%v", tc.dependency, names, limited, err)
		}
	}
}

func TestRustOptionalDependencyFeatureActivation(t *testing.T) {
	for _, tc := range []struct {
		name        string
		selected    []string
		definitions map[string][]string
		want        bool
	}{
		{"implicit", []string{"corelib"}, nil, true},
		{"disabled", nil, nil, false},
		{"explicit", []string{"extra"}, map[string][]string{"extra": {"dep:corelib"}}, true},
		{"transitive", []string{"outer"}, map[string][]string{"outer": {"inner"}, "inner": {"corelib/feature"}}, true},
		{"weak does not activate", []string{"outer"}, map[string][]string{"outer": {"corelib?/feature"}}, false},
		{"suppressed implicit", []string{"corelib"}, map[string][]string{"other": {"dep:corelib"}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := rustOptionalDependencyActive("corelib", tc.selected, tc.definitions); got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}
