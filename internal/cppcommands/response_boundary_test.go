package cppcommands

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestCompileCommandsRejectResponseFilesOutsideProject(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	secret := filepath.Join(outside, "secret.rsp")
	if err := os.WriteFile(secret, []byte("-DPRIVATE_VALUE=outside\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	paths := []string{secret}
	link := filepath.Join(root, "link.rsp")
	if err := os.Symlink(secret, link); err == nil {
		paths = append(paths, link)
	}
	for _, path := range paths {
		data, err := json.Marshal([]map[string]any{{"directory": root, "file": "main.cpp", "arguments": []string{"clang++", "@" + path}}})
		if err != nil {
			t.Fatal(err)
		}
		got := Parse(root, data)["main.cpp"]
		if len(got) != 1 || got[0].Valid || got[0].Macros["PRIVATE_VALUE"] != "" {
			t.Fatalf("external response file was interpreted: %+v", got)
		}
	}
}

func TestPinnedCompilationContextSurvivesRootReplacement(t *testing.T) {
	parent := t.TempDir()
	root, replacement := filepath.Join(parent, "project"), filepath.Join(parent, "replacement")
	for _, dir := range []string{root, replacement} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for dir, value := range map[string]string{root: "original", replacement: "outside"} {
		if err := os.WriteFile(filepath.Join(dir, "flags.rsp"), []byte("-DVALUE="+value+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal([]map[string]any{{"directory": root, "file": "main.cpp", "arguments": []string{"clang++", "@flags.rsp"}}})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "compile_commands.json"), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	pinned, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer pinned.Close()
	if err := os.Rename(root, filepath.Join(parent, "original")); err != nil {
		t.Skipf("cannot replace open project directory: %v", err)
	}
	if err := os.Symlink(replacement, root); err != nil {
		t.Skipf("cannot create a symbolic link: %v", err)
	}
	data, err := ReadRoot(pinned)
	if err != nil {
		t.Fatal(err)
	}
	result := ParseRoot(root, pinned, data)["main.cpp"]
	if len(result) != 1 || !result[0].Valid || result[0].Macros["VALUE"] != "original" {
		t.Fatalf("compilation context escaped pinned project: %+v", result)
	}
}

func TestPinnedHeaderChecksSurviveRootReplacement(t *testing.T) {
	parent := t.TempDir()
	root, replacement := filepath.Join(parent, "project"), filepath.Join(parent, "replacement")
	for _, dir := range []string{root, replacement} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "forced.h"), []byte("int safe_value;\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(replacement, "forced.h"), []byte("#define CHANGED 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	pinned, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer pinned.Close()
	cmd := parseArgumentsRooted(root, pinned, root, []string{"clang++", "-DHEADER=value.h", "-include", "forced.h"})
	if !cmd.MacroUnsafe {
		t.Fatal("expected forced header to require validation")
	}
	if err := os.Rename(root, filepath.Join(parent, "original")); err != nil {
		t.Skipf("cannot replace open directory: %v", err)
	}
	if err := os.Symlink(replacement, root); err != nil {
		t.Skipf("cannot create symbolic link: %v", err)
	}
	indexed := func(rel string) bool { return rel == "forced.h" }
	got := WithNeutralForcedMacrosRoot(root, pinned, cmd, indexed)
	if got.MacroUnsafe {
		t.Fatal("forced header check followed replacement root")
	}
	reference := "HEADER||" + EncodePriorIncludes([]PriorInclude{{Path: "forced.h"}})
	if !PriorIncludesSafeRoot(root, pinned, "main.cpp", reference, cmd, indexed) {
		t.Fatal("prior include check followed replacement root")
	}
}
