package gomod

import (
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"testing"
)

func TestIndexedImportDirWorkspaceReplacement(t *testing.T) {
	modules := Modules{"app": "example.com/app", "other": "example.com/other", "fork": "example.com/fork"}
	base := map[string]BuildFile{
		"go.work":      {Readable: true, UsesValid: true, Uses: []string{"./app", "./other"}, ReplacementsValid: true, Replacements: []Replacement{{OldPath: "example.com/lib", NewPath: "./fork"}}},
		"app/go.mod":   {Readable: true, RequiresValid: true, Requires: []Requirement{{Path: "example.com/lib", Version: "v1.0.0"}}, ReplacementsValid: true},
		"other/go.mod": {Readable: true, RequiresValid: true, ReplacementsValid: true},
	}
	cases := []struct {
		name   string
		mutate func(map[string]BuildFile)
		want   bool
	}{
		{"workspace replacement", func(map[string]BuildFile) {}, true},
		{"workspace overrides module replacement", func(f map[string]BuildFile) {
			v := f["app/go.mod"]
			v.Replacements = []Replacement{{OldPath: "example.com/lib", NewPath: "../else"}}
			f["app/go.mod"] = v
		}, true},
		{"not required", func(f map[string]BuildFile) { v := f["app/go.mod"]; v.Requires = nil; f["app/go.mod"] = v }, false},
		{"version-specific selection unknown", func(f map[string]BuildFile) {
			v := f["go.work"]
			v.Replacements[0].OldVersion = "v1.0.0"
			f["go.work"] = v
		}, false},
		{"external target", func(f map[string]BuildFile) {
			v := f["go.work"]
			v.Replacements[0].NewPath = "example.net/lib"
			v.Replacements[0].NewVersion = "v1.0.0"
			f["go.work"] = v
		}, false},
		{"replacement target is workspace module", func(f map[string]BuildFile) {
			v := f["go.work"]
			v.Replacements[0].NewPath = "./other"
			f["go.work"] = v
		}, false},
		{"overlapping requirement", func(f map[string]BuildFile) {
			v := f["other/go.mod"]
			v.Requires = []Requirement{{Path: "example.com/lib/pkg", Version: "v1.0.0"}}
			f["other/go.mod"] = v
		}, false},
		{"unknown requirements", func(f map[string]BuildFile) { v := f["other/go.mod"]; v.RequiresValid = false; f["other/go.mod"] = v }, false},
		{"overlapping workspace replacement", func(f map[string]BuildFile) {
			v := f["go.work"]
			v.Replacements = append(v.Replacements, Replacement{OldPath: "example.com/lib/pkg", NewPath: "./fork"})
			f["go.work"] = v
		}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := make(map[string]BuildFile)
			for k, v := range base {
				v.Replacements = append([]Replacement(nil), v.Replacements...)
				v.Requires = append([]Requirement(nil), v.Requires...)
				f[k] = v
			}
			tc.mutate(f)
			got, ok := modules.IndexedImportDir("app/main.go", "example.com/lib/pkg", f, "auto")
			if ok != tc.want || ok && got != "fork/pkg" {
				t.Fatalf("got %q, %v", got, ok)
			}
		})
	}
}

func TestIndexedImportDirNestedWorkspaceReplacementBase(t *testing.T) {
	modules := Modules{"group/app": "example.com/app", "group/fork": "example.com/fork"}
	files := map[string]BuildFile{
		"group/go.work":    {Readable: true, UsesValid: true, Uses: []string{"./app"}, ReplacementsValid: true, Replacements: []Replacement{{OldPath: "example.com/lib", NewPath: "./fork"}}},
		"group/app/go.mod": {Readable: true, RequiresValid: true, Requires: []Requirement{{Path: "example.com/lib", Version: "v1.0.0"}}, ReplacementsValid: true},
	}
	got, ok := modules.IndexedImportDir("group/app/main.go", "example.com/lib/pkg", files, "auto")
	if !ok || got != "group/fork/pkg" {
		t.Fatalf("got %q, %v", got, ok)
	}
	if got, ok = modules.IndexedImportDir("group/app/main.go", "example.com/lib/pkg", files, "off"); ok {
		t.Fatalf("workspace disabled but got %q", got)
	}
}

func TestWorkspaceReplacementMatchesGoList(t *testing.T) {
	cases := []struct {
		name, otherModule, appExtra, otherExtra, workExtra string
		goOK, resolves                                     bool
	}{
		{name: "valid workspace override", otherModule: "example.com/other", appExtra: "replace example.com/lib => ../missing\n", goOK: true, resolves: true},
		{name: "workspace resolves unrelated replacement conflict", otherModule: "example.com/other", appExtra: "replace example.com/unused => ../x\n", otherExtra: "replace example.com/unused => ../y\n", workExtra: "replace example.com/unused => ./z\n", goOK: true, resolves: true},
		{name: "duplicate workspace module path", otherModule: "example.com/app", goOK: false, resolves: false},
		{name: "unrelated conflicting replacements", otherModule: "example.com/other", appExtra: "replace example.com/unused => ../x\n", otherExtra: "replace example.com/unused => ../y\n", goOK: false, resolves: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			contents := map[string]string{
				"go.work":         "go 1.23\nuse (\n ./app\n ./other\n)\nreplace example.com/lib => ./fork\n" + tc.workExtra,
				"app/go.mod":      "module example.com/app\ngo 1.23\nrequire example.com/lib v1.0.0\n" + tc.appExtra,
				"app/main.go":     "package main\nimport \"example.com/lib/pkg\"\nfunc main(){pkg.Run()}\n",
				"other/go.mod":    "module " + tc.otherModule + "\ngo 1.23\n" + tc.otherExtra,
				"fork/go.mod":     "module example.com/lib\ngo 1.23\n",
				"fork/pkg/lib.go": "package pkg\nfunc Run(){}\n",
			}
			for name, value := range contents {
				p := filepath.Join(root, name)
				if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte(value), 0644); err != nil {
					t.Fatal(err)
				}
			}
			cmd := exec.Command("go", "list", "./...")
			cmd.Dir = filepath.Join(root, "app")
			cmd.Env = append(os.Environ(), "GOWORK=auto", "GOPROXY=off", "GOSUMDB=off", "GOTOOLCHAIN=local")
			output, err := cmd.CombinedOutput()
			if (err == nil) != tc.goOK {
				t.Fatalf("go list success = %v, output: %s", err == nil, output)
			}
			files := map[string]BuildFile{}
			modules := Modules{}
			for _, name := range []string{"go.work", "app/go.mod", "other/go.mod", "fork/go.mod"} {
				data := []byte(contents[name])
				rep, repOK := ParseReplacements(data)
				req, reqOK := ParseRequires(data)
				uses, usesOK := ParseWorkspaceUses(data)
				files[name] = BuildFile{Readable: true, Replacements: rep, ReplacementsValid: repOK, Requires: req, RequiresValid: reqOK, Uses: uses, UsesValid: usesOK}
				if name != "go.work" {
					modules[path.Dir(name)] = ParseModule(data)
				}
			}
			got, ok := modules.IndexedImportDir("app/main.go", "example.com/lib/pkg", files, "auto")
			if ok != tc.resolves || ok && got != "fork/pkg" {
				t.Fatalf("resolver = %q, %v; go list: %s", got, ok, output)
			}
		})
	}
}

func TestIndexedImportDirExplicitWorkspace(t *testing.T) {
	modules := Modules{"app": "example.com/app", "lib": "example.com/lib"}
	files := map[string]BuildFile{
		"group/go.work": {Readable: true, UsesValid: true, Uses: []string{"../app", "../lib"}, ReplacementsValid: true},
		"app/go.mod":    {Readable: true, RequiresValid: true, ReplacementsValid: true},
		"lib/go.mod":    {Readable: true, RequiresValid: true, ReplacementsValid: true},
	}
	if got, ok := modules.IndexedImportDir("app/main.go", "example.com/lib/pkg", files, "work:group/go.work"); !ok || got != "lib/pkg" {
		t.Fatalf("explicit workspace: %q, %v", got, ok)
	}
	if got, ok := modules.IndexedImportDir("app/main.go", "example.com/lib/pkg", files, "work:missing/go.work"); ok {
		t.Fatalf("missing workspace unexpectedly resolved: %q", got)
	}
}

func TestIndexedImportDirRejectsOverlappingRequiredModule(t *testing.T) {
	root := t.TempDir()
	contents := map[string]string{
		"go.mod":         "module example.com/root\ngo 1.23\nrequire example.com/root/sub v1.0.0\n",
		"main.go":        "package main\nimport _ \"example.com/root/sub/pkg\"\nfunc main() {}\n",
		"sub/pkg/own.go": "package pkg\n",
		"vendor/example.com/root/sub/pkg/vendor.go": "package pkg\n",
		"vendor/modules.txt":                        "# example.com/root/sub v1.0.0\n## explicit; go 1.23\nexample.com/root/sub/pkg\n",
	}
	for name, value := range contents {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(value), 0644); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command("go", "list", "example.com/root/sub/pkg")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOPROXY=off", "GOSUMDB=off", "GOTOOLCHAIN=local")
	output, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(output), "ambiguous import") {
		t.Fatalf("expected ambiguous import; error %v output %s", err, output)
	}
	files := map[string]BuildFile{"go.mod": {Readable: true, RequiresValid: true, Requires: []Requirement{{Path: "example.com/root/sub", Version: "v1.0.0"}}, ReplacementsValid: true}}
	if got, ok := (Modules{".": "example.com/root"}).IndexedImportDir("main.go", "example.com/root/sub/pkg", files, "off"); ok {
		t.Fatalf("ambiguous import resolved to %q", got)
	}
}

func TestIndexedImportDirRejectsReplacementWithOverlappingRequirement(t *testing.T) {
	modules := Modules{"app": "example.com/app", "fork": "example.com/lib"}
	files := map[string]BuildFile{"app/go.mod": {Readable: true, RequiresValid: true, Requires: []Requirement{{Path: "example.com/lib", Version: "v1.0.0"}, {Path: "example.com/lib/pkg", Version: "v1.0.0"}}, ReplacementsValid: true, Replacements: []Replacement{{OldPath: "example.com/lib", NewPath: "../fork"}}}}
	if got, ok := modules.IndexedImportDir("app/main.go", "example.com/lib/pkg", files, "off"); ok {
		t.Fatalf("overlapping requirement resolved to %q", got)
	}
}

func TestLocalReplacementWithVendorDoesNotResolveToFork(t *testing.T) {
	root := t.TempDir()
	contents := map[string]string{
		"app/go.mod":                            "module example.com/app\ngo 1.23\nrequire example.com/lib v1.0.0\nreplace example.com/lib => ../fork\n",
		"fork/go.mod":                           "module example.com/lib\ngo 1.23\n",
		"fork/pkg/lib.go":                       "package pkg\n",
		"app/vendor/example.com/lib/pkg/lib.go": "package pkg\n",
		"app/vendor/modules.txt":                "# example.com/lib v1.0.0 => ../fork\n## explicit; go 1.23\nexample.com/lib/pkg\n# example.com/lib => ../fork\n",
	}
	for name, value := range contents {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(value), 0644); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command("go", "list", "-f", "{{.Dir}}", "example.com/lib/pkg")
	cmd.Dir = filepath.Join(root, "app")
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOPROXY=off", "GOSUMDB=off", "GOTOOLCHAIN=local", "GOFLAGS=")
	output, err := cmd.CombinedOutput()
	if err != nil || strings.TrimSpace(string(output)) != filepath.Join(root, "app/vendor/example.com/lib/pkg") {
		t.Fatalf("go list = %s, %v", output, err)
	}
	for _, tc := range []struct{ flags, want string }{
		{"-mod=vendor", filepath.Join(root, "app/vendor/example.com/lib/pkg")},
		{"-mod=mod", filepath.Join(root, "fork/pkg")},
	} {
		cmd := exec.Command("go", "list", "-f", "{{.Dir}}", "example.com/lib/pkg")
		cmd.Dir = filepath.Join(root, "app")
		cmd.Env = append(os.Environ(), "GOWORK=off", "GOPROXY=off", "GOSUMDB=off", "GOTOOLCHAIN=local", "GOFLAGS="+tc.flags)
		output, err := cmd.CombinedOutput()
		if err != nil || strings.TrimSpace(string(output)) != tc.want {
			t.Fatalf("go list with %s = %s, %v; want %s", tc.flags, output, err, tc.want)
		}
	}
	modules := Modules{"app": "example.com/app", "fork": "example.com/lib"}
	files := map[string]BuildFile{"app/go.mod": {Readable: true, VendorPresent: true, RequiresValid: true, Requires: []Requirement{{Path: "example.com/lib", Version: "v1.0.0"}}, ReplacementsValid: true, Replacements: []Replacement{{OldPath: "example.com/lib", NewPath: "../fork"}}}}
	if got, ok := modules.IndexedImportDir("app/main.go", "example.com/lib/pkg", files, "off"); ok {
		t.Fatalf("vendored import incorrectly resolved to %q", got)
	}
}
