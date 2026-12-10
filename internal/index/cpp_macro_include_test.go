package index

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestIndexCppLiteralMacroInclude(t *testing.T) {
	root := t.TempDir()
	for path, content := range map[string]string{
		"main.cpp": "#define HEADER \"config.h\"\n#include HEADER\n",
		"config.h": "#define LIMIT 73\n",
	} {
		if err := os.WriteFile(filepath.Join(root, path), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	s := openStore(t)
	if _, err := Index(s, root, nil); err != nil {
		t.Fatal(err)
	}
	id, err := s.FileID("config.h")
	if err != nil {
		t.Fatal(err)
	}
	edges, err := s.IncomingEdges("file", id, "includes")
	if err != nil {
		t.Fatal(err)
	}
	if len(edges) != 1 || edges[0].File != "main.cpp" {
		t.Fatalf("incoming include edges: %+v", edges)
	}
}

func TestIndexCppAngleMacroUsesCompilerSearchAndRejectsConflicts(t *testing.T) {
	root := t.TempDir()
	for path, content := range map[string]string{
		"main.cpp":     "#define HEADER <config.h>\n#include HEADER\n",
		"config.h":     "int local;\n",
		"one/config.h": "int first;\n",
		"two/config.h": "int second;\n",
	} {
		file := filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeDB := func(dirs ...string) {
		t.Helper()
		var commands []map[string]any
		for _, dir := range dirs {
			commands = append(commands, map[string]any{"directory": root, "file": "main.cpp", "arguments": []string{"clang++", "-I" + dir, "main.cpp"}})
		}
		data, err := json.Marshal(commands)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "compile_commands.json"), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	s := openStore(t)
	check := func(file string, want int) {
		t.Helper()
		id, err := s.FileID(file)
		if err != nil {
			t.Fatal(err)
		}
		edges, err := s.IncomingEdges("file", id, "includes_system")
		if err != nil || len(edges) != want {
			t.Fatalf("%s: got %+v, %v; want %d", file, edges, err, want)
		}
	}
	writeDB("one")
	if _, err := Index(s, root, nil); err != nil {
		t.Fatal(err)
	}
	check("config.h", 0)
	check("one/config.h", 1)
	check("two/config.h", 0)
	writeDB("one", "two")
	if _, err := Index(s, root, nil); err != nil {
		t.Fatal(err)
	}
	check("config.h", 0)
	check("one/config.h", 0)
	check("two/config.h", 0)
}

func TestIndexCppAngleMacroDoesNotResolveAsQuotedInclude(t *testing.T) {
	root := t.TempDir()
	for path, content := range map[string]string{
		"main.cpp": "#define HEADER <config.h>\n#include HEADER\n",
		"config.h": "#define LIMIT 73\n",
	} {
		if err := os.WriteFile(filepath.Join(root, path), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	s := openStore(t)
	if _, err := Index(s, root, nil); err != nil {
		t.Fatal(err)
	}
	id, err := s.FileID("config.h")
	if err != nil {
		t.Fatal(err)
	}
	edges, err := s.IncomingEdges("file", id, "includes")
	if err != nil {
		t.Fatal(err)
	}
	if len(edges) != 0 {
		t.Fatalf("angle include incorrectly resolved as quoted include: %+v", edges)
	}
	unresolved, err := s.UnresolvedEdges("includes_system")
	if err != nil {
		t.Fatal(err)
	}
	if len(unresolved) != 1 || unresolved[0].Raw != "config.h" || unresolved[0].File != "main.cpp" {
		t.Fatalf("angle include was not retained for compiler-aware resolution: %+v", unresolved)
	}
}

func TestIndexCppQuotedIncludesDoNotGuessBySuffix(t *testing.T) {
	root := t.TempDir()
	for name, content := range map[string]string{
		"src/main.c":         "#include \"local.h\"\n#include \"config.h\"\n",
		"src/local.h":        "int local;\n",
		"unrelated/config.h": "int config;\n",
	} {
		filename := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(filename), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filename, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	s := openStore(t)
	if _, err := Index(s, root, nil); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		want int
	}{{"src/local.h", 1}, {"unrelated/config.h", 0}} {
		id, err := s.FileID(tc.name)
		if err != nil {
			t.Fatal(err)
		}
		edges, err := s.IncomingEdges("file", id, "includes")
		if err != nil || len(edges) != tc.want {
			t.Errorf("%s: edges=%+v err=%v; want %d", tc.name, edges, err, tc.want)
		}
	}
}
