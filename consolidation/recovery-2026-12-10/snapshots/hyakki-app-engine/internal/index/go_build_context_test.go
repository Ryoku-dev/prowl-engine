package index

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/neur0map/prowl/internal/gomod"
)

func TestGoVendorPresenceUsesPinnedProjectRoot(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows cannot rename an open directory")
	}
	parent := t.TempDir()
	root := filepath.Join(parent, "root")
	if err := os.MkdirAll(filepath.Join(root, "vendor"), 0700); err != nil {
		t.Fatal(err)
	}
	pinned, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer pinned.Close()
	if err := os.Rename(root, filepath.Join(parent, "original")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	if !goVendorPresent(pinned, ".", "", true) {
		t.Fatal("vendor lookup switched to the replacement root")
	}
}

func TestGoBuildContextRefresh(t *testing.T) {
	root := t.TempDir()
	write := func(name, value string) {
		t.Helper()
		file := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("go.work", "go 1.23\nuse (\n ./app\n ./lib\n)\nreplace example.com/old => ./lib\n")
	write("app/go.mod", "module example.com/app\nrequire example.com/old v1.2.3\nreplace example.com/old => ../lib\n")
	s := openStore(t)
	read := func() map[string]gomod.BuildFile {
		t.Helper()
		if _, err := Index(s, root, nil); err != nil {
			t.Fatal(err)
		}
		raw, err := s.GetMeta("go_build_context")
		if err != nil {
			t.Fatal(err)
		}
		var got map[string]gomod.BuildFile
		if err := json.Unmarshal([]byte(raw), &got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	got := read()
	if work := got["go.work"]; !work.Readable || !work.UsesValid || len(work.Uses) != 2 || !work.ReplacementsValid || len(work.Replacements) != 1 || work.Replacements[0].Active {
		t.Fatalf("workspace metadata: %+v", work)
	}
	if mod := got["app/go.mod"]; !mod.Readable || !mod.RequiresValid || len(mod.Requires) != 1 || mod.Requires[0].Path != "example.com/old" || !mod.ReplacementsValid || len(mod.Replacements) != 1 || mod.Replacements[0].NewPath != "../lib" {
		t.Fatalf("module metadata: %+v", mod)
	}
	write("go.work", "use (\n./app\n")
	if err := os.Remove(filepath.Join(root, "app/go.mod")); err != nil {
		t.Fatal(err)
	}
	got = read()
	if got["go.work"].UsesValid {
		t.Fatalf("malformed workspace accepted: %+v", got)
	}
	if _, ok := got["app/go.mod"]; ok {
		t.Fatalf("deleted module retained: %+v", got)
	}
}

func TestGoBuildContextReadFailurePreservesUnknown(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.work"), make([]byte, (1<<20)+1), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := indexedGoBuildContext(context.Background(), root, []string{"go.work", "missing/go.mod"})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"go.work", "missing/go.mod"} {
		if got[name].Readable || got[name].UsesValid || got[name].ReplacementsValid {
			t.Fatalf("%s: %+v", name, got[name])
		}
	}
}

func TestExplicitGoWorkspaceModeAndSignature(t *testing.T) {
	root := t.TempDir()
	first := filepath.Join(root, "one", "go.work")
	second := filepath.Join(root, "two", "go.work")
	t.Setenv("GOWORK", first)
	if got := goWorkspaceMode(root); got != "work:one/go.work" {
		t.Fatalf("first mode = %q", got)
	}
	a, err := Signature(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOWORK", second)
	if got := goWorkspaceMode(root); got != "work:two/go.work" {
		t.Fatalf("second mode = %q", got)
	}
	b, err := Signature(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	if a == b {
		t.Fatal("switching explicit workspace must invalidate signature")
	}
	t.Setenv("GOWORK", filepath.Join(root, "..", "go.work"))
	if got := goWorkspaceMode(root); got != "other" {
		t.Fatalf("external workspace mode = %q", got)
	}
	t.Setenv("GOWORK", "relative/go.work")
	if got := goWorkspaceMode(root); got != "other" {
		t.Fatalf("relative workspace mode = %q", got)
	}
}

func TestExplicitGoWorkspaceChangesIndexedEdges(t *testing.T) {
	root := t.TempDir()
	for name, body := range map[string]string{
		"one/go.work":    "go 1.23\nuse (\n ../app\n ../lib\n)\n",
		"two/go.work":    "go 1.23\nuse ../app\n",
		"app/go.mod":     "module example.com/app\ngo 1.23\n",
		"app/main.go":    "package app\nimport \"example.com/lib/pkg\"\nfunc Run() { pkg.Save() }\n",
		"lib/go.mod":     "module example.com/lib\ngo 1.23\n",
		"lib/pkg/pkg.go": "package pkg\nfunc Save() {}\n",
	} {
		file := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	s := openStore(t)
	for _, tc := range []struct {
		name string
		want int
	}{{"one", 1}, {"two", 0}, {"one", 1}} {
		t.Setenv("GOWORK", filepath.Join(root, tc.name, "go.work"))
		if _, err := Index(s, root, nil); err != nil {
			t.Fatal(err)
		}
		target, err := s.FileID("lib/pkg/pkg.go")
		if err != nil {
			t.Fatal(err)
		}
		edges, err := s.IncomingEdges("file", target, "pkg")
		if err != nil {
			t.Fatal(err)
		}
		if len(edges) != tc.want {
			t.Fatalf("workspace %s: got edges %+v, want %d", tc.name, edges, tc.want)
		}
	}
}

func TestGoWorkspaceOutsideProjectDoesNotInventStandaloneLinks(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "project")
	for name, body := range map[string]string{
		"go.work":            "go 1.23\nuse ./other\n",
		"project/go.mod":     "module example.com/app\ngo 1.23\n",
		"project/main.go":    "package app\nimport \"example.com/app/pkg\"\nfunc Run(){pkg.Save()}\n",
		"project/pkg/pkg.go": "package pkg\nfunc Save(){}\n",
	} {
		file := filepath.Join(parent, name)
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("GOWORK", "auto")
	s := openStore(t)
	if _, err := Index(s, root, nil); err != nil {
		t.Fatal(err)
	}
	target, err := s.FileID("pkg/pkg.go")
	if err != nil {
		t.Fatal(err)
	}
	edges, err := s.IncomingEdges("file", target, "pkg")
	if err != nil {
		t.Fatal(err)
	}
	if len(edges) != 0 {
		t.Fatalf("unexpected edges with unindexed parent workspace: %+v", edges)
	}
}

func TestGoVendorPresenceInvalidatesSignatureAndContext(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/app\ngo 1.23\n"), 0600); err != nil {
		t.Fatal(err)
	}
	before, err := Signature(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	beforeContext, err := indexedGoBuildContext(context.Background(), root, []string{"go.mod"})
	if err != nil {
		t.Fatal(err)
	}
	if beforeContext["go.mod"].VendorPresent {
		t.Fatal("vendor unexpectedly present")
	}
	if err := os.Mkdir(filepath.Join(root, "vendor"), 0700); err != nil {
		t.Fatal(err)
	}
	after, err := Signature(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	afterContext, err := indexedGoBuildContext(context.Background(), root, []string{"go.mod"})
	if err != nil {
		t.Fatal(err)
	}
	if before == after || !afterContext["go.mod"].VendorPresent {
		t.Fatalf("vendor change not reflected: %x %x %+v", before, after, afterContext["go.mod"])
	}
}

func TestGoVendoredReplacementDoesNotCreateForkEdge(t *testing.T) {
	t.Setenv("GOWORK", "off")
	root := t.TempDir()
	files := map[string]string{
		"go.mod":                            "module example.com/app\ngo 1.23\nrequire example.com/lib v1.0.0\nreplace example.com/lib => ./fork\n",
		"main.go":                           "package app\nimport \"example.com/lib/pkg\"\nfunc Run() { pkg.Save() }\n",
		"fork/go.mod":                       "module example.com/lib\ngo 1.23\n",
		"fork/pkg/lib.go":                   "package pkg\nfunc Save() {}\n",
		"vendor/example.com/lib/pkg/lib.go": "package pkg\nfunc Save() {}\n",
		"vendor/modules.txt":                "# example.com/lib v1.0.0 => ./fork\n## explicit; go 1.23\nexample.com/lib/pkg\n# example.com/lib => ./fork\n",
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
	s := openStore(t)
	if _, err := Index(s, root, nil); err != nil {
		t.Fatal(err)
	}
	target, err := s.FileID("fork/pkg/lib.go")
	if err != nil {
		t.Fatal(err)
	}
	edges, err := s.IncomingEdges("file", target, "pkg")
	if err != nil {
		t.Fatal(err)
	}
	if len(edges) != 0 {
		t.Fatalf("vendored import linked to replacement: %+v", edges)
	}
}

func TestGoFlagsVendorModeInvalidatesSignature(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/app\ngo 1.23\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOFLAGS", "-mod=mod")
	modSignature, err := Signature(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, err := indexedGoBuildContext(context.Background(), root, []string{"go.mod"})
	if err != nil || ctx["go.mod"].VendorPresent {
		t.Fatalf("mod mode: %+v %v", ctx, err)
	}
	t.Setenv("GOFLAGS", "-mod=vendor")
	vendorSignature, err := Signature(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, err = indexedGoBuildContext(context.Background(), root, []string{"go.mod"})
	if err != nil || !ctx["go.mod"].VendorPresent || vendorSignature == modSignature {
		t.Fatalf("vendor mode: %+v %v signatures %x %x", ctx, err, modSignature, vendorSignature)
	}
	t.Setenv("GOFLAGS", "-mod=mod -modfile=other.mod")
	ctx, err = indexedGoBuildContext(context.Background(), root, []string{"go.mod"})
	if err != nil || !ctx["go.mod"].VendorPresent {
		t.Fatalf("unknown flags: %+v %v", ctx, err)
	}
}

func TestPersistentGoFlagsChangeContextAndSignature(t *testing.T) {
	root := t.TempDir()
	goenv := filepath.Join(t.TempDir(), "go.env")
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/app\ngo 1.23\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "vendor"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOENV", goenv)
	t.Setenv("GOFLAGS", "")
	t.Setenv("GOTOOLCHAIN", "local")
	writeFlags := func(flags string) {
		t.Helper()
		if err := os.WriteFile(goenv, []byte("GOFLAGS="+flags+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	writeFlags("-mod=mod")
	before, err := Signature(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	contextBefore, err := indexedGoBuildContext(context.Background(), root, []string{"go.mod"})
	if err != nil || contextBefore["go.mod"].VendorPresent || contextBefore["go.mod"].FlagsUnknown {
		t.Fatalf("mod mode: %+v %v", contextBefore, err)
	}
	writeFlags("-mod=vendor")
	after, err := Signature(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	contextAfter, err := indexedGoBuildContext(context.Background(), root, []string{"go.mod"})
	if err != nil || !contextAfter["go.mod"].VendorPresent || contextAfter["go.mod"].FlagsUnknown || before == after {
		t.Fatalf("vendor mode: %+v %v %x %x", contextAfter, err, before, after)
	}
	t.Setenv("GOFLAGS", "-mod=mod")
	overridden, err := indexedGoBuildContext(context.Background(), root, []string{"go.mod"})
	if err != nil || overridden["go.mod"].VendorPresent {
		t.Fatalf("environment override: %+v %v", overridden, err)
	}
}

func TestGoFlagsWorkWithoutGoExecutable(t *testing.T) {
	root := t.TempDir()
	t.Setenv("GOFLAGS", "")
	t.Setenv("GOENV", "off")
	t.Setenv("GOROOT", "")
	t.Setenv("PATH", t.TempDir())
	flags, known := effectiveGoFlags(context.Background(), root)
	if !known || flags != "" || goFlagsUnknown(flags, known) {
		t.Fatalf("no Go executable: %q %v", flags, known)
	}
}

func TestGoFlagsUnknownWhenEnvUnreadable(t *testing.T) {
	root := t.TempDir()
	t.Setenv("GOFLAGS", "")
	t.Setenv("GOENV", root)
	flags, known := effectiveGoFlags(context.Background(), root)
	if known || !goFlagsUnknown(flags, known) {
		t.Fatalf("unreadable GOENV: %q %v", flags, known)
	}
}

func TestPersistentGoFlagsMatchGoTool(t *testing.T) {
	root, config := t.TempDir(), filepath.Join(t.TempDir(), "env")
	t.Setenv("GOENV", config)
	t.Setenv("GOFLAGS", "")
	t.Setenv("GOTOOLCHAIN", "local")
	for _, value := range []string{"-mod=mod", "-mod=vendor", ""} {
		if err := os.WriteFile(config, []byte("GOFLAGS="+value+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("go", "env", "GOFLAGS")
		cmd.Dir = root
		output, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		got, known := effectiveGoFlags(context.Background(), root)
		if !known || got != strings.TrimSpace(string(output)) {
			t.Fatalf("Go returned %q; resolver = %q, known %v", output, got, known)
		}
	}
}

func TestGoWrapperWithoutKnownRootIsAmbiguous(t *testing.T) {
	root, fake := t.TempDir(), t.TempDir()
	t.Setenv("GOFLAGS", "")
	t.Setenv("GOENV", "off")
	t.Setenv("GOROOT", "")
	bin := filepath.Join(fake, "bin")
	if err := os.MkdirAll(bin, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(fake, "pkg", "tool"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "go"), []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	flags, known := effectiveGoFlags(context.Background(), root)
	if known || !goFlagsUnknown(flags, known) {
		t.Fatalf("wrapper should be unknown: %q, %v", flags, known)
	}
	t.Setenv("GOFLAGS", "-mod=mod")
	flags, known = effectiveGoFlags(context.Background(), root)
	if !known || flags != "-mod=mod" {
		t.Fatalf("explicit environment should take precedence: %q, %v", flags, known)
	}
}

func TestGoFlagsWithoutExecutableStillReadUserConfig(t *testing.T) {
	root := t.TempDir()
	t.Setenv("GOFLAGS", "")
	t.Setenv("GOROOT", "")
	t.Setenv("PATH", t.TempDir())
	cfg := filepath.Join(t.TempDir(), "go-env")
	if err := os.WriteFile(cfg, []byte("GOFLAGS=-mod=vendor\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOENV", cfg)
	flags, known := effectiveGoFlags(context.Background(), root)
	if !known || flags != "-mod=vendor" {
		t.Fatalf("persisted flags without go: %q, %v", flags, known)
	}
}

func TestGoDefaultFlagsMatchRealTool(t *testing.T) {
	root := t.TempDir()
	t.Setenv("GOENV", "off")
	t.Setenv("GOFLAGS", "")
	t.Setenv("GOROOT", "")
	t.Setenv("GOTOOLCHAIN", "local")
	cmd := exec.Command("go", "env", "GOFLAGS")
	cmd.Dir = root
	output, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	flags, known := effectiveGoFlags(context.Background(), root)
	if !known || flags != strings.TrimSpace(string(output)) {
		t.Fatalf("go reports %q; got %q known %v", output, flags, known)
	}
}

func TestGoRootConfigPrecedenceMatchesGoTool(t *testing.T) {
	root := t.TempDir()
	persisted, process := filepath.Join(root, "persisted"), filepath.Join(root, "process")
	for _, dir := range []string{persisted, process} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(persisted, "go.env"), []byte("GOFLAGS=-mod=vendor\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(process, "go.env"), []byte("GOFLAGS=-mod=mod\n"), 0600); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(root, "env")
	if err := os.WriteFile(config, []byte("GOROOT="+persisted+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOENV", config)
	t.Setenv("GOFLAGS", "")
	t.Setenv("GOROOT", process)
	t.Setenv("GOTOOLCHAIN", "local")
	cmd := exec.Command("go", "env", "GOFLAGS")
	cmd.Dir = root
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go env: %v", err)
	}
	flags, known := effectiveGoFlags(context.Background(), root)
	if !known || flags != strings.TrimSpace(string(out)) {
		t.Fatalf("go env=%q, Prowl=%q known=%v", out, flags, known)
	}
}

func TestGoWorkspaceModeUsesPinnedProjectRoot(t *testing.T) {
	t.Setenv("GOWORK", "auto")
	base := t.TempDir()
	root := filepath.Join(base, "project")
	replacement := filepath.Join(base, "replacement")
	for _, d := range []string{root, replacement} {
		if err := os.Mkdir(d, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "go.work"), []byte("go 1.23\n"), 0600); err != nil {
		t.Fatal(err)
	}
	pinned, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer pinned.Close()
	if err := os.Rename(root, filepath.Join(base, "original")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(replacement, root); err != nil {
		t.Fatal(err)
	}
	if got := goWorkspaceModeRoot(root, pinned); got != "auto-parent" {
		t.Fatalf("mode = %q; expected pinned workspace", got)
	}
}

func TestRelativeGoEnvUsesPinnedRoot(t *testing.T) {
	t.Setenv("GOFLAGS", "")
	t.Setenv("GOENV", "go.env")
	base := t.TempDir()
	root := filepath.Join(base, "project")
	replacement := filepath.Join(base, "replacement")
	for dir, flags := range map[string]string{root: "-mod=readonly", replacement: "-mod=vendor"} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "go.env"), []byte("GOFLAGS="+flags+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	pinned, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer pinned.Close()
	if err := os.Rename(root, filepath.Join(base, "original")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(replacement, root); err != nil {
		t.Fatal(err)
	}
	flags, ok := effectiveGoFlagsRoot(context.Background(), root, pinned)
	if !ok || flags != "-mod=readonly" {
		t.Fatalf("flags = %q, known = %v", flags, ok)
	}
}
