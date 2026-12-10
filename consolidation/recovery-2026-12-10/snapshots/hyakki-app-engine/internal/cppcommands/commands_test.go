package cppcommands

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestCommandAndResponseArguments(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "flags.rsp"), []byte(`-I "include dir" @nested.rsp`), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "nested.rsp"), []byte(`-iquote 'quote dir'`), 0644); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal([]map[string]any{{"directory": root, "file": "main.cpp", "command": `clang++ @flags.rsp -c main.cpp`}})
	db := Parse(root, b)
	got := db["main.cpp"][0]
	if !got.Valid || len(got.User) != 1 || got.User[0] != filepath.Join(root, "include dir") || len(got.Quote) != 1 || got.Quote[0] != filepath.Join(root, "quote dir") {
		t.Fatalf("bad command: %+v", got)
	}
}

func TestUnsafeCommandsAreNotResolved(t *testing.T) {
	root := t.TempDir()
	for _, command := range []string{`clang++ -I$(evil) main.cpp`, `clang++ -Ifoo; evil`, `clang++ -I"unterminated`, `clang++ @missing.rsp main.cpp`, "clang++ -Ifoo\n-Ibar", `clang++ -- -Ifoo main.cpp`} {
		b, _ := json.Marshal([]map[string]any{{"directory": root, "file": "main.cpp", "command": command}})
		db := Parse(root, b)
		if db["main.cpp"][0].Valid {
			t.Errorf("unsafe command accepted: %s", command)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "cycle.rsp"), []byte("@cycle.rsp"), 0644); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal([]map[string]any{{"directory": root, "file": "main.cpp", "arguments": []string{"clang++", "@cycle.rsp"}}})
	if Parse(root, b)["main.cpp"][0].Valid {
		t.Fatal("cyclic response file accepted")
	}
}

func TestDiscoverBuildDatabases(t *testing.T) {
	root := t.TempDir()
	write := func(name, body string) {
		t.Helper()
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
	}
	db := func(dir string) string {
		return fmt.Sprintf(`[{"directory":%q,"file":"main.cpp","arguments":["clang++","-I%s","main.cpp"]}]`, root, dir)
	}
	read := func() Database {
		t.Helper()
		b, err := Read(root)
		if err != nil {
			t.Fatal(err)
		}
		return Parse(root, b)
	}
	write("build/compile_commands.json", db("one"))
	if got := read()["main.cpp"]; len(got) != 1 || filepath.Base(got[0].User[0]) != "one" {
		t.Fatalf("build discovery: %+v", got)
	}
	write("cmake-build-debug/compile_commands.json", db("two"))
	if got := read()["main.cpp"]; len(got) != 2 {
		t.Fatalf("multiple configurations must all be considered: %+v", got)
	}
	write("compile_commands.json", db("root"))
	if got := read()["main.cpp"]; len(got) != 1 || filepath.Base(got[0].User[0]) != "root" {
		t.Fatalf("root database should take precedence: %+v", got)
	}
}

func TestDiscoverCMakePresetDatabase(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "out", "build", "debug")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal([]map[string]any{{"directory": root, "file": "main.cpp", "arguments": []string{"clang++", "-Iinclude", "main.cpp"}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "compile_commands.json"), body, 0644); err != nil {
		t.Fatal(err)
	}
	b, err := Read(root)
	if err != nil {
		t.Fatal(err)
	}
	if got := Parse(root, b)["main.cpp"]; len(got) != 1 || !got[0].Valid {
		t.Fatalf("preset discovery: %+v", got)
	}
}

func TestDiscoveryToleratesOutAsFile(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "out"), []byte("file"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(root); err != nil {
		t.Fatal(err)
	}
}

func TestCompilerHeaderMacroArguments(t *testing.T) {
	s := parseArguments(t.TempDir(), []string{"clang++", `-DHEADER="first.h"`, "-D", `ALIAS=HEADER`, "-UHEADER", "-DHEADER=<second.h>"})
	if !s.Valid {
		t.Fatal("invalid command")
	}
	if p, sys, ok := s.HeaderMacro("ALIAS"); !ok || !sys || p != "second.h" {
		t.Fatalf("got %q %t %t", p, sys, ok)
	}
	if _, _, ok := parseArguments(t.TempDir(), []string{"clang++", `-DHEADER="old.h"`, "-U", "HEADER"}).HeaderMacro("HEADER"); ok {
		t.Fatal("undefined macro resolved")
	}
	if _, _, ok := parseArguments(t.TempDir(), []string{"clang++", "-DA=B", "-DB=A"}).HeaderMacro("A"); ok {
		t.Fatal("cycle resolved")
	}
}

func TestForcedIncludeMakesCompilerMacroUnknown(t *testing.T) {
	for _, flag := range []string{"-include", "-imacros"} {
		s := parseArguments(t.TempDir(), []string{"clang++", `-DHEADER="one.h"`, flag, "config.h"})
		if !s.Valid {
			t.Fatalf("%s invalidated unrelated search paths", flag)
		}
		if _, _, ok := s.HeaderMacro("HEADER"); ok {
			t.Fatalf("%s can redefine HEADER", flag)
		}
	}
}

func TestHeaderMacroAliasWithLocalChanges(t *testing.T) {
	s := parseArguments(t.TempDir(), []string{"clang++", "-DHEADER=ALIAS", `-DALIAS="value.h"`})
	if p, _, ok := s.DirectHeaderMacro("HEADER|OTHER"); !ok || p != "value.h" {
		t.Fatalf("unrelated local change: %q %t", p, ok)
	}
	if _, _, ok := s.DirectHeaderMacro("HEADER|ALIAS,OTHER"); ok {
		t.Fatal("locally changed alias resolved")
	}
}

func TestNeutralForcedIncludeDoesNotClearOtherMacroHazards(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "forced.h"), []byte("int x;\n"), 0644); err != nil {
		t.Fatal(err)
	}
	for _, replacement := range []string{"_Pra\\\ngma", "%:%:"} {
		s := parseArguments(root, []string{"clang++", `-DHEADER="value.h"`, "-DX=" + replacement, "-include", "forced.h"})
		s = WithNeutralForcedMacros(root, s, func(rel string) bool { return rel == "forced.h" })
		if _, _, ok := s.HeaderMacro("HEADER"); ok {
			t.Fatalf("unsafe replacement %q became usable", replacement)
		}
	}
}
