package gomod

import "testing"

func TestParseModule(t *testing.T) {
	for _, tc := range []struct{ source, want string }{
		{"module example.com/app\n", "example.com/app"},
		{"module example.com/a+b\n", "example.com/a+b"},
		{"module \"example.com/app/v2\" // comment\n", "example.com/app/v2"},
		{"module `example.com/app`\n", "example.com/app"},
		{"// module ignored\nmodule\texample.com/app // comment\n", "example.com/app"},
		{"module example.com/../app\n", ""},
		{"module \"example.com/app\" trailing\n", ""},
		{"module example.com/app\nmodule example.com/other\n", ""},
		{"module example.com/app extra\n", ""},
		{"module\nmodule example.com/app\n", ""},
		{"module example.com/a?b\n", ""},
		{"go 1.25\n", ""},
	} {
		if got := ParseModule([]byte(tc.source)); got != tc.want {
			t.Errorf("ParseModule(%q) = %q, want %q", tc.source, got, tc.want)
		}
	}
}

func TestPackageImportPathUsesNearestBoundary(t *testing.T) {
	modules := Modules{".": "example.com/root", "nested": "example.com/other/v2", "nested/broken": "", "separate": "example.com/separate"}
	for _, tc := range []struct {
		file, want string
		ok         bool
	}{
		{"root.go", "example.com/root", true},
		{"pkg/file.go", "example.com/root/pkg", true},
		{"nested/pkg/file.go", "example.com/other/v2/pkg", true},
		{"nested/broken/file.go", "", false},
		{"nested/broken/sub/file.go", "", false},
		{"separate/file.go", "example.com/separate", true},
		{"../outside.go", "", false},
		{"nested/../root.go", "", false},
	} {
		got, ok := modules.PackageImportPath(tc.file)
		if got != tc.want || ok != tc.ok {
			t.Errorf("PackageImportPath(%q) = %q, %v; want %q, %v", tc.file, got, ok, tc.want, tc.ok)
		}
	}
}

func TestImportDirHonorsNestedBoundariesAndAmbiguity(t *testing.T) {
	modules := Modules{".": "example.com/root", "nested": "example.com/nested", "broken": "", "duplicate": "example.com/nested"}
	for _, tc := range []struct {
		name, want string
		ok         bool
	}{
		{"example.com/root", ".", true},
		{"example.com/root/pkg", "pkg", true},
		{"example.com/root/nested", "", false},
		{"example.com/root/broken/x", "", false},
		{"example.com/nested/pkg", "", false},
		{"example.com/unrelated", "", false},
	} {
		got, ok := modules.ImportDir(tc.name)
		if got != tc.want || ok != tc.ok {
			t.Errorf("ImportDir(%q) = %q, %v; want %q, %v", tc.name, got, ok, tc.want, tc.ok)
		}
	}
	delete(modules, "duplicate")
	if got, ok := modules.ImportDir("example.com/nested/pkg"); !ok || got != "nested/pkg" {
		t.Fatalf("nested import = %q, %v", got, ok)
	}
}

func TestSameModuleUsesNearestValidBoundary(t *testing.T) {
	modules := Modules{".": "example.com/root", "nested": "example.com/nested", "broken": "", "duplicate": "example.com/root"}
	for _, tc := range []struct {
		a, b string
		want bool
	}{
		{"a.go", "pkg/b.go", true},
		{"nested/a.go", "nested/pkg/b.go", true},
		{"a.go", "nested/b.go", false},
		{"a.go", "duplicate/b.go", false},
		{"broken/a.go", "broken/b.go", false},
		{"../a.go", "b.go", false},
	} {
		if got := modules.SameModule(tc.a, tc.b); got != tc.want {
			t.Errorf("SameModule(%q, %q) = %v, want %v", tc.a, tc.b, got, tc.want)
		}
	}
}
