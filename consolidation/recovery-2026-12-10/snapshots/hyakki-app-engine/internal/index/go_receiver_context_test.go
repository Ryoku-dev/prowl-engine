package index

import (
	"go/build"
	"go/build/constraint"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestGoReceiverConstraintHeader(t *testing.T) {
	for _, tc := range []struct{ file, content, want string }{
		{"x.go", "package p\n//go:build ignored\n", ""},
		{"linux.go", "package p\n", ""},
		{"x_linux.go", "package p\n", "linux"},
		{"x_linux_amd64_test.go", "package p\n", "linux && amd64"},
		{"x.go", "// +build linux darwin\n// +build amd64\n\npackage p\n", "(linux || darwin) && amd64"},
		{"x.go", "// +build linux\npackage p\n", ""},
		{"x.go", "//go:build linux &&\n\npackage p\n", "?"},
		{"x.go", "//go:build linux\n//go:build darwin\n\npackage p\n", "?"},
		{"x.go", "/*\n//go:build windows\n*/\npackage p\n", ""},
	} {
		if got := goReceiverConstraint(tc.file, []byte(tc.content)); got != tc.want {
			t.Errorf("%q %q: got %q want %q", tc.file, tc.content, got, tc.want)
		}
	}
}

func TestGoReceiverConstraintMatchesGoBuild(t *testing.T) {
	files := map[string]string{
		"a.go":                  "package p\n",
		"b_linux.go":            "package p\n",
		"c_linux_amd64_test.go": "//go:build enterprise || boringcrypto\n\npackage p\n",
		"d.go":                  "// +build linux darwin\n// +build amd64 arm64\n\npackage p\n",
		"e.go":                  "/* copyright */\n//go:build android && !cgo\n\npackage p\n",
		"f.go":                  "// header\n\n// +build windows\n\npackage p\n",
		"g.go":                  "// +build linux\npackage p\n",
	}
	root := t.TempDir()
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(root, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, target := range []struct {
		os, arch string
		tags     []string
		cgo      bool
	}{
		{"linux", "amd64", nil, false}, {"android", "arm64", []string{"enterprise"}, false},
		{"windows", "amd64", []string{"linux", "goexperiment.boringcrypto"}, true},
		{"darwin", "arm64", nil, true}, {"ios", "arm64", []string{"windows"}, false},
	} {
		ctx := build.Default
		ctx.GOOS = target.os
		ctx.GOARCH = target.arch
		ctx.BuildTags = target.tags
		ctx.CgoEnabled = target.cgo
		for name, data := range files {
			want, err := ctx.MatchFile(root, name)
			if err != nil {
				t.Fatal(err)
			}
			raw := goReceiverConstraint(name, []byte(data))
			got := true
			if raw != "" {
				x, err := constraint.Parse("//go:build " + raw)
				if err != nil {
					t.Fatal(err)
				}
				got = x.Eval(func(tag string) bool {
					if tag == target.os || tag == target.arch || tag == ctx.Compiler || (tag == "cgo" && target.cgo) {
						return true
					}
					if (target.os == "android" && tag == "linux") || (target.os == "illumos" && tag == "solaris") || (target.os == "ios" && tag == "darwin") {
						return true
					}
					if tag == "boringcrypto" {
						tag = "goexperiment.boringcrypto"
					}
					return slices.Contains(ctx.BuildTags, tag) || slices.Contains(ctx.ToolTags, tag) || slices.Contains(ctx.ReleaseTags, tag)
				})
			}
			if got != want {
				t.Errorf("%s %s/%s tags=%v constraint=%q: got %v want %v", name, target.os, target.arch, target.tags, raw, got, want)
			}
		}
	}
}
