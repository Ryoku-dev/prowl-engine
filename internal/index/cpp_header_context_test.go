package index

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestCppInheritedHeaderContextAndFreshness(t *testing.T) {
	root := t.TempDir()
	for name, body := range map[string]string{
		"src/a.cpp": "#include <outer.h>\n", "inc/outer.h": "#include <inner.h>\n", "inc/inner.h": "#include <outer.h>\nint inner;\n",
	} {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
	}
	db, _ := json.Marshal([]map[string]any{{"directory": root, "file": "src/a.cpp", "arguments": []string{"clang++", "-Ifirst", "-Iinc", "src/a.cpp"}}})
	if err := os.WriteFile(filepath.Join(root, "compile_commands.json"), db, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "first"), 0755); err != nil {
		t.Fatal(err)
	}
	opt := Options{Ignore: []string{"first/**"}}
	s := openStore(t)
	check := func(want int) {
		t.Helper()
		if _, err := IndexWithOptions(s, root, opt); err != nil {
			t.Fatal(err)
		}
		id, err := s.FileID("inc/inner.h")
		if err != nil {
			t.Fatal(err)
		}
		edges, err := s.IncomingEdges("file", id, "includes_system")
		if err != nil || len(edges) != want {
			t.Fatalf("inner edges: %+v, %v, want %d", edges, err, want)
		}
	}
	before, err := SignatureWithOptions(root, opt)
	if err != nil {
		t.Fatal(err)
	}
	check(1)
	id, err := s.FileID("inc/inner.h")
	if err != nil {
		t.Fatal(err)
	}
	deps, err := s.TransitiveDependents(id)
	if err != nil {
		t.Fatal(err)
	}
	seenSource := false
	for _, dep := range deps {
		if dep.File == "src/a.cpp" {
			seenSource = true
		}
	}
	if !seenSource {
		t.Fatalf("translation unit missing from nested impact: %+v", deps)
	}
	if err := os.WriteFile(filepath.Join(root, "first/inner.h"), []byte("int shadow;\n"), 0644); err != nil {
		t.Fatal(err)
	}
	after, err := SignatureWithOptions(root, opt)
	if err != nil {
		t.Fatal(err)
	}
	if before == after {
		t.Fatal("inherited context shadow did not invalidate snapshot")
	}
	check(0)
	if err := os.Remove(filepath.Join(root, "first/inner.h")); err != nil {
		t.Fatal(err)
	}
	restored, err := SignatureWithOptions(root, opt)
	if err != nil || restored != before {
		t.Fatalf("restored snapshot: %d, %v, want %d", restored, err, before)
	}
	check(1)
}

func TestCppInheritedHeaderContextConflicts(t *testing.T) {
	root := t.TempDir()
	for name, body := range map[string]string{
		"a.cpp": "#include <outer.h>\n", "b.cpp": "#include <outer.h>\n", "shared/outer.h": "#include <inner.h>\n", "one/inner.h": "int one;\n", "two/inner.h": "int two;\n",
	} {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
	}
	db, _ := json.Marshal([]map[string]any{
		{"directory": root, "file": "a.cpp", "arguments": []string{"clang++", "-Ishared", "-Ione", "a.cpp"}},
		{"directory": root, "file": "b.cpp", "arguments": []string{"clang++", "-Ishared", "-Itwo", "b.cpp"}},
	})
	if err := os.WriteFile(filepath.Join(root, "compile_commands.json"), db, 0644); err != nil {
		t.Fatal(err)
	}
	s := openStore(t)
	if _, err := Index(s, root, nil); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"one/inner.h", "two/inner.h"} {
		id, err := s.FileID(name)
		if err != nil {
			t.Fatal(err)
		}
		edges, err := s.IncomingEdges("file", id, "includes_system")
		if err != nil || len(edges) != 0 {
			t.Fatalf("ambiguous header %s: %+v %v", name, edges, err)
		}
	}
}

func TestCppHeaderContextThroughCompilerMacro(t *testing.T) {
	root := t.TempDir()
	for name, body := range map[string]string{"main.cpp": "#include HEADER\n", "inc/outer.h": "#include <inner.h>\n", "inc/inner.h": "int inner;\n"} {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
	}
	b, err := json.Marshal([]map[string]any{{"directory": root, "file": "main.cpp", "arguments": []string{"clang++", `-DHEADER=<outer.h>`, "-Iinc", "main.cpp"}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "compile_commands.json"), b, 0644); err != nil {
		t.Fatal(err)
	}
	s := openStore(t)
	if _, err := Index(s, root, nil); err != nil {
		t.Fatal(err)
	}
	id, err := s.FileID("inc/inner.h")
	if err != nil {
		t.Fatal(err)
	}
	edges, err := s.IncomingEdges("file", id, "includes_system")
	if err != nil || len(edges) != 1 {
		t.Fatalf("inner include: %+v, %v", edges, err)
	}
	deps, err := s.TransitiveDependents(id)
	if err != nil {
		t.Fatal(err)
	}
	for _, dep := range deps {
		if dep.File == "main.cpp" {
			return
		}
	}
	t.Fatalf("missing translation unit in dependents: %+v", deps)
}

func TestCppDirectCommandMacroWhenSourceIsAlsoIncluded(t *testing.T) {
	root := t.TempDir()
	for name, body := range map[string]string{
		"outer.cpp": "#define HEADER <two.h>\n#include \"inner.cpp\"\n",
		"inner.cpp": "#include HEADER\n", "inc/one.h": "int one;\n", "inc/two.h": "int two;\n",
	} {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
	}
	db, err := json.Marshal([]map[string]any{
		{"directory": root, "file": "outer.cpp", "arguments": []string{"clang++", "-Iinc", "outer.cpp"}},
		{"directory": root, "file": "inner.cpp", "arguments": []string{"clang++", "-Iinc", `-DHEADER=<one.h>`, "inner.cpp"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "compile_commands.json"), db, 0644); err != nil {
		t.Fatal(err)
	}
	s := openStore(t)
	if _, err := Index(s, root, nil); err != nil {
		t.Fatal(err)
	}
	id, err := s.FileID("inc/one.h")
	if err != nil {
		t.Fatal(err)
	}
	edges, err := s.IncomingEdges("file", id, "includes_compiler_macro")
	if err != nil || len(edges) != 0 {
		t.Fatalf("direct command macro is not valid in the includer: %+v %v", edges, err)
	}
}
