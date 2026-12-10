package index

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestCppConditionalCompilerContextAndFreshness(t *testing.T) {
	root := t.TempDir()
	for name, body := range map[string]string{"main.cpp": "#if FEATURE\n#include <one.h>\n#else\n#include <two.h>\n#endif\n", "headers/one.h": "int one;\n", "headers/two.h": "int two;\n"} {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(root, "first"), 0755); err != nil {
		t.Fatal(err)
	}
	write := func(flags ...string) {
		t.Helper()
		var entries []map[string]any
		for _, f := range flags {
			entries = append(entries, map[string]any{"directory": root, "file": "main.cpp", "arguments": []string{"clang++", f, "-Ifirst", "-Iheaders", "main.cpp"}})
		}
		b, err := json.Marshal(entries)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "compile_commands.json"), b, 0644); err != nil {
			t.Fatal(err)
		}
	}
	opt := Options{Ignore: []string{"first/**"}}
	s := openStore(t)
	check := func(one, two int) {
		t.Helper()
		if _, err := IndexWithOptions(s, root, opt); err != nil {
			t.Fatal(err)
		}
		for name, want := range map[string]int{"headers/one.h": one, "headers/two.h": two} {
			id, err := s.FileID(name)
			if err != nil {
				t.Fatal(err)
			}
			edges, err := s.IncomingEdges("file", id, "includes_system")
			if err != nil || len(edges) != want {
				t.Fatalf("%s: %+v %v, want %d", name, edges, err, want)
			}
		}
	}
	write("-DFEATURE=1")
	check(1, 0)
	before, err := SignatureWithOptions(root, opt)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "first/one.h"), []byte("int shadow;\n"), 0644); err != nil {
		t.Fatal(err)
	}
	after, err := SignatureWithOptions(root, opt)
	if err != nil || before == after {
		t.Fatalf("active shadow not tracked: %d %d %v", before, after, err)
	}
	check(0, 0)
	if err := os.Remove(filepath.Join(root, "first/one.h")); err != nil {
		t.Fatal(err)
	}
	write("-UFEATURE")
	check(0, 1)
	write("-DFEATURE=1", "-UFEATURE")
	check(1, 1)
	write("-DOTHER=1")
	check(0, 0)
}
