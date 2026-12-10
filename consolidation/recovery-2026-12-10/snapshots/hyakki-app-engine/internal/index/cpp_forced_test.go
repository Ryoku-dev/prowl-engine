package index

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestCppForcedHeaderImpactAndFreshness(t *testing.T) {
	for _, flag := range []string{"-include", "-imacros"} {
		t.Run(flag, func(t *testing.T) {
			root := t.TempDir()
			for name, body := range map[string]string{"src/main.cpp": "int main() {}\n", "include/forced.h": "#include <nested.h>\n", "include/nested.h": "int nested;\n"} {
				p := filepath.Join(root, name)
				if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte(body), 0644); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.MkdirAll(filepath.Join(root, "cwd"), 0755); err != nil {
				t.Fatal(err)
			}
			b, err := json.Marshal([]map[string]any{{"directory": filepath.Join(root, "cwd"), "file": filepath.Join(root, "src/main.cpp"), "arguments": []string{"clang++", flag, "forced.h", "-I" + filepath.Join(root, "include"), filepath.Join(root, "src/main.cpp")}}})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, "compile_commands.json"), b, 0644); err != nil {
				t.Fatal(err)
			}
			opt := Options{Ignore: []string{"cwd/**"}}
			s := openStore(t)
			check := func(want bool) {
				t.Helper()
				if _, err := IndexWithOptions(s, root, opt); err != nil {
					t.Fatal(err)
				}
				id, err := s.FileID("include/nested.h")
				if err != nil {
					t.Fatal(err)
				}
				deps, err := s.TransitiveDependents(id)
				if err != nil {
					t.Fatal(err)
				}
				found := false
				for _, d := range deps {
					if d.File == "src/main.cpp" {
						found = true
					}
				}
				if found != want {
					t.Fatalf("nested impact %+v, want main %v", deps, want)
				}
			}
			before, err := SignatureWithOptions(root, opt)
			if err != nil {
				t.Fatal(err)
			}
			check(true)
			if err := os.WriteFile(filepath.Join(root, "cwd/forced.h"), []byte("int shadow;\n"), 0644); err != nil {
				t.Fatal(err)
			}
			after, err := SignatureWithOptions(root, opt)
			if err != nil {
				t.Fatal(err)
			}
			if after == before {
				t.Fatal("forced include shadow did not invalidate")
			}
			check(false)
		})
	}
}

func TestCppForcedHeaderConflictingCommands(t *testing.T) {
	root := t.TempDir()
	for name, body := range map[string]string{"main.cpp": "int main() {}\n", "forced.h": "int forced;\n"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
	}
	entries := []map[string]any{
		{"directory": root, "file": "main.cpp", "arguments": []string{"clang++", "-include", "forced.h", "main.cpp"}},
		{"directory": root, "file": "main.cpp", "arguments": []string{"clang++", "main.cpp"}},
	}
	b, err := json.Marshal(entries)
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
	id, err := s.FileID("forced.h")
	if err != nil {
		t.Fatal(err)
	}
	edges, err := s.IncomingEdges("file", id, "cpp_forced")
	if err != nil || len(edges) != 0 {
		t.Fatalf("forced include not shared by all configs: %+v %v", edges, err)
	}
}

func TestCppMacroAfterNeutralForcedHeader(t *testing.T) {
	for _, flag := range []string{"-include", "-imacros"} {
		t.Run(flag, func(t *testing.T) {
			root := t.TempDir()
			for name, body := range map[string]string{"main.cpp": "#include HEADER\n", "forced.h": "struct Empty {};\n", "value.h": "int value;\n"} {
				if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0644); err != nil {
					t.Fatal(err)
				}
			}
			b, err := json.Marshal([]map[string]any{{"directory": root, "file": "main.cpp", "arguments": []string{"clang++", `-DHEADER="value.h"`, flag, "forced.h", "main.cpp"}}})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, "compile_commands.json"), b, 0644); err != nil {
				t.Fatal(err)
			}
			s := openStore(t)
			assert := func(want int) {
				t.Helper()
				if _, err := Index(s, root, nil); err != nil {
					t.Fatal(err)
				}
				id, err := s.FileID("value.h")
				if err != nil {
					t.Fatal(err)
				}
				edges, err := s.IncomingEdges("file", id, "includes_compiler_macro")
				if err != nil || len(edges) != want {
					t.Fatalf("edges %+v %v, want %d", edges, err, want)
				}
			}
			assert(1)
			if err := os.WriteFile(filepath.Join(root, "forced.h"), []byte("#define HEADER \"wrong.h\"\n"), 0644); err != nil {
				t.Fatal(err)
			}
			assert(0)
			if err := os.WriteFile(filepath.Join(root, "forced.h"), []byte("struct Empty {};\n"), 0644); err != nil {
				t.Fatal(err)
			}
			assert(1)
		})
	}
}

func TestCppForcedHeaderDoesNotUseItsOwnCompileMacros(t *testing.T) {
	root := t.TempDir()
	for name, body := range map[string]string{"main.cpp": "int main() {}\n", "forced.h": "#include HEADER\n", "one.h": "int one;\n", "two.h": "int two;\n"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
	}
	db, err := json.Marshal([]map[string]any{
		{"directory": root, "file": "main.cpp", "arguments": []string{"clang++", "-include", "forced.h", `-DHEADER="two.h"`, "main.cpp"}},
		{"directory": root, "file": "forced.h", "arguments": []string{"clang++", `-DHEADER="one.h"`, "forced.h"}},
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
	id, err := s.FileID("one.h")
	if err != nil {
		t.Fatal(err)
	}
	edges, err := s.IncomingEdges("file", id, "includes_compiler_macro")
	if err != nil || len(edges) != 0 {
		t.Fatalf("forced header used only its own macro context: %+v %v", edges, err)
	}
}
