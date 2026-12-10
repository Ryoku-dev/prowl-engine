package query

import (
	"reflect"
	"testing"
)

func TestRustCfgFeatureExpressions(t *testing.T) {
	enabled := map[string]bool{"a": true}
	for _, tc := range []struct {
		attr                                  string
		known, recognized, active, determined bool
	}{
		{`#[cfg(all(feature = "a", not(feature = "b")))]`, true, true, true, true},
		{`#[cfg(any(feature = "b", feature = "a"))]`, true, true, true, true},
		{`#[cfg(all(feature = "a", target_os = "linux"))]`, true, true, false, false},
		{`#[cfg(all(feature = "b", target_os = "linux"))]`, true, true, false, true},
		{`#[cfg(any(feature = "a", target_os = "linux"))]`, true, true, true, true},
		{`#[cfg(not(feature = "a"))]`, false, true, false, false},
		{`#[cfg(all())]`, true, true, true, true},
		{`#[cfg(any())]`, true, true, false, true},
		{`#[cfg_attr(feature = "a", path = "x.rs")]`, true, false, false, false},
		{`#[cfg(all(feature = "a",))]`, true, true, true, true},
	} {
		r, a, d := rustCfgFeatureValue(tc.attr, enabled, tc.known)
		if r != tc.recognized || a != tc.active || d != tc.determined {
			t.Errorf("%s: got (%v,%v,%v)", tc.attr, r, a, d)
		}
	}
}

func TestRustCfgSuppressesInactiveFunctionCalls(t *testing.T) {
	source := "use crate::store::save as persist;\n#[cfg(feature = \"extra\")]\nfn run() { persist(); }\n"
	for _, tc := range []struct {
		name     string
		features []string
		known    bool
		want     bool
	}{
		{"enabled", []string{"extra"}, true, true},
		{"disabled", nil, true, false},
		{"unknown", nil, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := rustImportAliasCallPositionsForModulesWithFeatures(source, "save", []string{"client"}, []string{"store"}, tc.features, tc.known)
			if (len(got) > 0) != tc.want {
				t.Fatalf("got %v", got)
			}
		})
	}
}

func TestRustCfgInnerAttributes(t *testing.T) {
	for _, tc := range []struct {
		features                []string
		known, present, limited bool
	}{
		{[]string{"extra"}, true, true, false},
		{nil, true, false, false},
		{nil, false, false, true},
	} {
		contents := map[string]string{"src/lib.rs": "#![cfg(feature = \"extra\")]\nmod store;\n", "src/store.rs": "fn save() {}\n"}
		graphs, err := rustBinaryModulesWithFeatures([]string{"src/lib.rs", "src/store.rs"}, "src/store.rs", func(file string) (string, bool, error) { return contents[file], true, nil }, tc.features, tc.known)
		if err != nil {
			t.Fatal(err)
		}
		_, limited := graphs[rustConditionalGraph]
		if (len(graphs["src/store.rs"]) != 0) != tc.present || limited != tc.limited {
			t.Fatalf("unexpected graph %v", graphs)
		}
	}
}

func TestRustCfgAttrSelectsModulePath(t *testing.T) {
	contents := map[string]string{
		"src/lib.rs":    "#[cfg_attr(feature = \"extra\", path = \"custom.rs\")]\nmod store;\n",
		"src/store.rs":  "fn save() {}\n",
		"src/custom.rs": "fn save() {}\n",
	}
	files := []string{"src/lib.rs", "src/store.rs", "src/custom.rs"}
	for _, tc := range []struct {
		name     string
		features []string
		known    bool
		expected string
		limited  bool
	}{
		{"enabled", []string{"extra"}, true, "src/custom.rs", false},
		{"disabled", nil, true, "src/store.rs", false},
		{"unknown", nil, false, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			graphs, err := rustBinaryModulesWithFeatures(files, "src/store.rs", func(file string) (string, bool, error) { return contents[file], true, nil }, tc.features, tc.known)
			if err != nil {
				t.Fatal(err)
			}
			_, limited := graphs[rustConditionalGraph]
			if limited != tc.limited {
				t.Fatalf("limited=%v", limited)
			}
			for _, file := range []string{"src/store.rs", "src/custom.rs"} {
				if (len(graphs[file]) > 0) != (file == tc.expected) {
					t.Fatalf("unexpected graph: %v", graphs)
				}
			}
		})
	}
}

func TestRustCfgAttrMultipleAndNested(t *testing.T) {
	enabled := map[string]bool{"a": true, "b": true}
	for _, tc := range []struct {
		attr       string
		known      bool
		want       []string
		determined bool
	}{
		{`#[cfg_attr(feature = "a", cfg(feature = "b"), path = "custom.rs")]`, true, []string{`#[cfg(feature = "b")]`, `#[path = "custom.rs"]`}, true},
		{`#[cfg_attr(feature = "a", cfg_attr(feature = "b", path = "custom.rs"))]`, true, []string{`#[path = "custom.rs"]`}, true},
		{`#[cfg_attr(feature = "missing", arbitrary(thing), path = "custom.rs")]`, true, nil, true},
		{`#[cfg_attr(target_os = "linux", path = "custom.rs")]`, true, nil, false},
		{`#[cfg_attr(feature = "a", unsupported)]`, true, nil, false},
	} {
		got, recognized, determined := rustExpandCfgAttrs(tc.attr, enabled, tc.known)
		if !recognized || determined != tc.determined || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: got %v, recognized=%v determined=%v", tc.attr, got, recognized, determined)
		}
	}
}

func TestRustCfgAttrMultipleAttributesReachModuleGraph(t *testing.T) {
	contents := map[string]string{
		"src/lib.rs":    "#[cfg_attr(feature = \"a\", cfg(feature = \"b\"), cfg_attr(feature = \"b\", path = \"custom.rs\"))]\nmod store;\n",
		"src/store.rs":  "fn save() {}\n",
		"src/custom.rs": "fn save() {}\n",
	}
	files := []string{"src/lib.rs", "src/store.rs", "src/custom.rs"}
	for _, tc := range []struct {
		features []string
		expected string
		limited  bool
	}{
		{[]string{"a", "b"}, "src/custom.rs", false},
		{[]string{"a"}, "", false},
		{nil, "src/store.rs", false},
	} {
		graphs, err := rustBinaryModulesWithFeatures(files, "src/store.rs", func(file string) (string, bool, error) { return contents[file], true, nil }, tc.features, true)
		if err != nil {
			t.Fatal(err)
		}
		_, limited := graphs[rustConditionalGraph]
		if limited != tc.limited {
			t.Fatalf("limited=%v graph=%v", limited, graphs)
		}
		for _, file := range []string{"src/store.rs", "src/custom.rs"} {
			if (len(graphs[file]) > 0) != (file == tc.expected) {
				t.Fatalf("features %v: unexpected graph %v", tc.features, graphs)
			}
		}
	}
}

func TestRustExplicitTargetCfg(t *testing.T) {
	cfg := map[string]bool{"unix": true, `target_os="linux"`: true}
	for _, tc := range []struct {
		attr        string
		want, known bool
	}{
		{`#[cfg(unix)]`, true, true},
		{`#[cfg(windows)]`, false, true},
		{`#[cfg(target_os = "linux")]`, true, true},
		{`#[cfg(any(windows, target_os = "linux"))]`, true, true},
		{`#[cfg(all(unix, not(target_os = "windows")))]`, true, true},
	} {
		_, got, known := rustCfgFeatureValue(tc.attr, nil, false, cfg)
		if got != tc.want || known != tc.known {
			t.Errorf("%s: got %v %v", tc.attr, got, known)
		}
	}
	if _, _, known := rustCfgFeatureValue(`#[cfg(unix)]`, nil, false); known {
		t.Fatal("unknown target was treated as known")
	}
	_, got, known := rustCfgFeatureValue(`#[cfg(unix)]`, nil, false, map[string]bool{})
	if got || !known {
		t.Fatal("empty explicit cfg must be known false")
	}
}

func TestWithRustCfgValidation(t *testing.T) {
	q := New(nil)
	for _, input := range [][]string{{"bad("}, {`feature="x"`}, {"9bad"}, {`target_os=123`}, {" unix"}} {
		if _, err := q.WithRustCfg(input); err == nil {
			t.Errorf("accepted %q", input)
		}
	}
	cfg, err := q.WithRustCfg([]string{`target_os = "linux"`, "unix"})
	if err != nil || !cfg.rustCfg[`target_os="linux"`] || !cfg.rustCfg["unix"] {
		t.Fatalf("invalid normalized cfg: %#v %v", cfg, err)
	}
}
