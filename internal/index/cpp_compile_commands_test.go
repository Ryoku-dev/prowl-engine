package index

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestCppCompileCommandsIncludes(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"src/main.cpp":    "#include \"choice.h\"\n#include <choice.h>\n#include <masked.h>\n",
		"src/choice.h":    "int local;\n",
		"quote/choice.h":  "int quote;\n",
		"first/choice.h":  "int first;\n",
		"second/choice.h": "int second;\n",
		"first/masked.h":  "int masked;\n",
		"second/masked.h": "int wrong;\n",
	}
	for name, content := range files {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	commands := []map[string]any{{"directory": root, "file": "src/main.cpp", "arguments": []string{"clang++", "-iquote", "quote", "-I", "first", "-Isecond", "-c", "src/main.cpp"}}}
	data, _ := json.Marshal(commands)
	if err := os.WriteFile(filepath.Join(root, "compile_commands.json"), data, 0644); err != nil {
		t.Fatal(err)
	}
	s := openStore(t)
	if _, err := Index(s, root, []string{"first/masked.h"}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, kind string
		want       int
	}{{"src/choice.h", "includes", 1}, {"quote/choice.h", "includes", 0}, {"first/choice.h", "includes_system", 1}, {"second/choice.h", "includes_system", 0}, {"second/masked.h", "includes_system", 0}} {
		id, err := s.FileID(tc.name)
		if err != nil {
			t.Fatal(err)
		}
		edges, err := s.IncomingEdges("file", id, tc.kind)
		if err != nil || len(edges) != tc.want {
			t.Errorf("%s %s: %+v %v, want %d", tc.name, tc.kind, edges, err, tc.want)
		}
	}
}

func TestCppCompileCommandsFingerprint(t *testing.T) {
	root := t.TempDir()
	db := filepath.Join(root, "compile_commands.json")
	if err := os.WriteFile(db, []byte("[]"), 0644); err != nil {
		t.Fatal(err)
	}
	first, err := SignatureWithOptions(root, Options{Ignore: []string{"compile_commands.json"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(db, []byte("[ ]"), 0644); err != nil {
		t.Fatal(err)
	}
	second, err := SignatureWithOptions(root, Options{Ignore: []string{"compile_commands.json"}})
	if err != nil {
		t.Fatal(err)
	}
	if first == second {
		t.Fatal("ignored compilation database change did not invalidate signature")
	}
}

func TestCppCompileCommandsConflictsAndReindex(t *testing.T) {
	root := t.TempDir()
	for name, content := range map[string]string{"main.cpp": "#include <value.h>\n", "one/value.h": "int one;\n", "two/value.h": "int two;\n"} {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	writeDB := func(args ...[]string) {
		t.Helper()
		entries := make([]map[string]any, 0, len(args))
		for _, arg := range args {
			entries = append(entries, map[string]any{"directory": root, "file": "main.cpp", "arguments": arg})
		}
		b, err := json.Marshal(entries)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "compile_commands.json"), b, 0644); err != nil {
			t.Fatal(err)
		}
	}
	one := []string{"clang++", "-Ione", "main.cpp"}
	two := []string{"clang++", "-Itwo", "main.cpp"}
	s := openStore(t)
	writeDB(one, two)
	if _, err := Index(s, root, nil); err != nil {
		t.Fatal(err)
	}
	id, err := s.FileID("one/value.h")
	if err != nil {
		t.Fatal(err)
	}
	edges, err := s.IncomingEdges("file", id, "includes_system")
	if err != nil || len(edges) != 0 {
		t.Fatalf("conflicting commands: %+v %v", edges, err)
	}
	writeDB(one)
	if _, err := Index(s, root, nil); err != nil {
		t.Fatal(err)
	}
	edges, err = s.IncomingEdges("file", id, "includes_system")
	if err != nil || len(edges) != 1 {
		t.Fatalf("after database change: %+v %v", edges, err)
	}
	deps, err := s.TransitiveDependents(id)
	if err != nil || len(deps) != 1 || deps[0].File != "main.cpp" {
		t.Fatalf("angle include blast radius: %+v %v", deps, err)
	}
	writeDB([]string{"clang++", "@flags.rsp", "-Ione", "main.cpp"})
	if _, err := Index(s, root, nil); err != nil {
		t.Fatal(err)
	}
	edges, err = s.IncomingEdges("file", id, "includes_system")
	if err != nil || len(edges) != 0 {
		t.Fatalf("unknown response file: %+v %v", edges, err)
	}
}

func TestCppIncludeShadowInvalidatesFingerprintAndResolution(t *testing.T) {
	root := t.TempDir()
	for name, body := range map[string]string{"main.cpp": "#define CONFIG <config.h>\n#include CONFIG\n", "second/config.h": "int indexed;\n"} {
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
	commands := []map[string]any{{"directory": root, "file": "main.cpp", "arguments": []string{"clang++", "-Ifirst", "-Isecond", "main.cpp"}}}
	data, _ := json.Marshal(commands)
	if err := os.WriteFile(filepath.Join(root, "compile_commands.json"), data, 0644); err != nil {
		t.Fatal(err)
	}
	opt := Options{Ignore: []string{"first/**"}}
	signature := func() uint64 {
		t.Helper()
		sig, err := SignatureWithOptions(root, opt)
		if err != nil {
			t.Fatal(err)
		}
		return sig
	}
	s := openStore(t)
	assertEdges := func(want int) {
		t.Helper()
		if _, err := IndexWithOptions(s, root, opt); err != nil {
			t.Fatal(err)
		}
		id, err := s.FileID("second/config.h")
		if err != nil {
			t.Fatal(err)
		}
		got, err := s.IncomingEdges("file", id, "includes_system")
		if err != nil || len(got) != want {
			t.Fatalf("edges %+v err %v, want %d", got, err, want)
		}
	}
	before := signature()
	assertEdges(1)
	shadow := filepath.Join(root, "first/config.h")
	if err := os.WriteFile(shadow, []byte("int ignored;\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if after := signature(); after == before {
		t.Fatal("ignored earlier header did not invalidate snapshot")
	}
	assertEdges(0)
	if err := os.Remove(shadow); err != nil {
		t.Fatal(err)
	}
	if after := signature(); after != before {
		t.Fatal("removing shadow did not restore snapshot")
	}
	assertEdges(1)
}

func TestCppResponseFileChangesInvalidateAndResolve(t *testing.T) {
	root := t.TempDir()
	for name, body := range map[string]string{"main.cpp": "#include <choice.h>\n", "one/choice.h": "int one;\n", "two/choice.h": "int two;\n"} {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
	}
	data, _ := json.Marshal([]map[string]any{{"directory": root, "file": "main.cpp", "command": "clang++ @flags.rsp main.cpp"}})
	if err := os.WriteFile(filepath.Join(root, "compile_commands.json"), data, 0644); err != nil {
		t.Fatal(err)
	}
	opt := Options{Ignore: []string{"flags.rsp", "nested.rsp"}}
	signature := func() uint64 {
		t.Helper()
		sig, err := SignatureWithOptions(root, opt)
		if err != nil {
			t.Fatal(err)
		}
		return sig
	}
	s := openStore(t)
	assert := func(one, two int) {
		t.Helper()
		if _, err := IndexWithOptions(s, root, opt); err != nil {
			t.Fatal(err)
		}
		for path, want := range map[string]int{"one/choice.h": one, "two/choice.h": two} {
			id, err := s.FileID(path)
			if err != nil {
				t.Fatal(err)
			}
			edges, err := s.IncomingEdges("file", id, "includes_system")
			if err != nil || len(edges) != want {
				t.Fatalf("%s: %+v %v, want %d", path, edges, err, want)
			}
		}
	}
	missing := signature()
	assert(0, 0)
	rsp := filepath.Join(root, "flags.rsp")
	if err := os.WriteFile(rsp, []byte("-Ione"), 0644); err != nil {
		t.Fatal(err)
	}
	first := signature()
	if first == missing {
		t.Fatal("creating response file did not invalidate signature")
	}
	assert(1, 0)
	if err := os.WriteFile(rsp, []byte("@nested.rsp"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "nested.rsp"), []byte("-Ione"), 0644); err != nil {
		t.Fatal(err)
	}
	nested := signature()
	assert(1, 0)
	if err := os.WriteFile(filepath.Join(root, "nested.rsp"), []byte("-Itwo"), 0644); err != nil {
		t.Fatal(err)
	}
	if signature() == nested {
		t.Fatal("changing nested response file did not invalidate signature")
	}
	if signature() == first {
		t.Fatal("changing ignored response file did not invalidate signature")
	}
	assert(0, 1)
}

func TestCppBuildDatabaseDiscoveryAndFreshness(t *testing.T) {
	root := t.TempDir()
	for name, body := range map[string]string{"main.cpp": "#include <choice.h>\n", "one/choice.h": "int one;\n", "two/choice.h": "int two;\n"} {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
	}
	opt := Options{Ignore: []string{"build/**", "cmake-build-debug/**"}}
	sig := func() uint64 {
		t.Helper()
		s, e := SignatureWithOptions(root, opt)
		if e != nil {
			t.Fatal(e)
		}
		return s
	}
	write := func(dir, include string) {
		t.Helper()
		p := filepath.Join(root, dir, "compile_commands.json")
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		b, err := json.Marshal([]map[string]any{{"directory": root, "file": "main.cpp", "arguments": []string{"clang++", "-I" + include, "main.cpp"}}})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, b, 0644); err != nil {
			t.Fatal(err)
		}
	}
	s := openStore(t)
	assert := func(one, two int) {
		t.Helper()
		if _, err := IndexWithOptions(s, root, opt); err != nil {
			t.Fatal(err)
		}
		for path, want := range map[string]int{"one/choice.h": one, "two/choice.h": two} {
			id, err := s.FileID(path)
			if err != nil {
				t.Fatal(err)
			}
			edges, err := s.IncomingEdges("file", id, "includes_system")
			if err != nil || len(edges) != want {
				t.Fatalf("%s got %v, %v, want %d", path, edges, err, want)
			}
		}
	}
	before := sig()
	assert(0, 0)
	write("build", "one")
	first := sig()
	if first == before {
		t.Fatal("ignored build database creation did not invalidate")
	}
	assert(1, 0)
	write("cmake-build-debug", "two")
	if sig() == first {
		t.Fatal("new conflicting configuration did not invalidate")
	}
	assert(0, 0)
	if err := os.Remove(filepath.Join(root, "build", "compile_commands.json")); err != nil {
		t.Fatal(err)
	}
	assert(0, 1)
}

func TestCppCompilerMacroHeaderAndConflicts(t *testing.T) {
	root := t.TempDir()
	for name, body := range map[string]string{"main.cpp": "#include HEADER\n", "one.h": "int one;\n", "two.h": "int two;\n"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
	}
	write := func(values ...string) {
		t.Helper()
		var entries []map[string]any
		for _, value := range values {
			entries = append(entries, map[string]any{"directory": root, "file": "main.cpp", "arguments": []string{"clang++", "-DHEADER=" + value, "main.cpp"}})
		}
		b, err := json.Marshal(entries)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "compile_commands.json"), b, 0644); err != nil {
			t.Fatal(err)
		}
	}
	s := openStore(t)
	assert := func(one, two int) {
		t.Helper()
		if _, err := Index(s, root, nil); err != nil {
			t.Fatal(err)
		}
		for name, want := range map[string]int{"one.h": one, "two.h": two} {
			id, err := s.FileID(name)
			if err != nil {
				t.Fatal(err)
			}
			edges, err := s.IncomingEdges("file", id, "includes_compiler_macro")
			if err != nil || len(edges) != want {
				t.Fatalf("%s: %+v %v, want %d", name, edges, err, want)
			}
		}
	}
	write(`"one.h"`)
	assert(1, 0)
	write(`"one.h"`, `"two.h"`)
	assert(0, 0)
	write(`"two.h"`)
	assert(0, 1)
}

func TestCppCompilerMacroShadowFreshness(t *testing.T) {
	root := t.TempDir()
	for name, body := range map[string]string{"main.cpp": "#include HEADER\n", "second/value.h": "int target;\n"} {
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
	b, err := json.Marshal([]map[string]any{{"directory": root, "file": "main.cpp", "arguments": []string{"clang++", `-DHEADER=<value.h>`, "-Ifirst", "-Isecond", "main.cpp"}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "compile_commands.json"), b, 0644); err != nil {
		t.Fatal(err)
	}
	opt := Options{Ignore: []string{"first/**"}}
	signature := func() uint64 {
		t.Helper()
		x, err := SignatureWithOptions(root, opt)
		if err != nil {
			t.Fatal(err)
		}
		return x
	}
	s := openStore(t)
	assert := func(want int) {
		t.Helper()
		if _, err := IndexWithOptions(s, root, opt); err != nil {
			t.Fatal(err)
		}
		id, err := s.FileID("second/value.h")
		if err != nil {
			t.Fatal(err)
		}
		edges, err := s.IncomingEdges("file", id, "includes_compiler_macro")
		if err != nil || len(edges) != want {
			t.Fatalf("edges %+v %v, want %d", edges, err, want)
		}
		deps, err := s.TransitiveDependents(id)
		if err != nil || len(deps) != want {
			t.Fatalf("dependents %+v %v, want %d", deps, err, want)
		}
	}
	before := signature()
	assert(1)
	shadow := filepath.Join(root, "first/value.h")
	if err := os.WriteFile(shadow, []byte("int shadow;\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if signature() == before {
		t.Fatal("ignored shadow did not invalidate macro include")
	}
	assert(0)
	if err := os.Remove(shadow); err != nil {
		t.Fatal(err)
	}
	assert(1)
}

func TestCppSystemDuplicateDoesNotSuppressOtherUserIncludes(t *testing.T) {
	root := t.TempDir()
	for name, content := range map[string]string{"main.cpp": "#include <choice.h>\n", "sys/choice.h": "int system;\n", "user/choice.h": "int user;\n"} {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	data, err := json.Marshal([]map[string]any{{"directory": root, "file": "main.cpp", "arguments": []string{"clang++", "-Isys", "-Iuser", "-isystem", "sys", "main.cpp"}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "compile_commands.json"), data, 0644); err != nil {
		t.Fatal(err)
	}
	s := openStore(t)
	if _, err := Index(s, root, nil); err != nil {
		t.Fatal(err)
	}
	id, err := s.FileID("user/choice.h")
	if err != nil {
		t.Fatal(err)
	}
	edges, err := s.IncomingEdges("file", id, "includes_system")
	if err != nil || len(edges) != 1 {
		t.Fatalf("user header after duplicate system directory: %+v %v", edges, err)
	}
}

func TestCppCompilerMacroAfterLocalDirectives(t *testing.T) {
	root := t.TempDir()
	for name, body := range map[string]string{"main.cpp": "#define UNRELATED 1\n#undef ABSENT\n#include HEADER\n", "value.h": "int value;\n"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
	}
	write := func(defs ...string) {
		t.Helper()
		args := append([]string{"clang++"}, defs...)
		args = append(args, "main.cpp")
		b, err := json.Marshal([]map[string]any{{"directory": root, "file": "main.cpp", "arguments": args}})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "compile_commands.json"), b, 0644); err != nil {
			t.Fatal(err)
		}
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
		edges, err := s.IncomingEdges("file", id, "includes_compiler_macro_direct")
		if err != nil || len(edges) != want {
			t.Fatalf("got %+v %v, want %d", edges, err, want)
		}
	}
	write(`-DHEADER="value.h"`)
	assert(1)
	write("-DHEADER=ALIAS", `-DALIAS="value.h"`)
	assert(1)
	write("-DHEADER=UNRELATED", `-DUNRELATED="value.h"`)
	assert(0)
}

func TestCppCompilerMacroAfterNeutralInclude(t *testing.T) {
	root := t.TempDir()
	for name, body := range map[string]string{"main.cpp": "#include \"neutral.h\"\n#include HEADER\n", "neutral.h": "struct Neutral {};\n", "value.h": "int value;\n"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
	}
	b, err := json.Marshal([]map[string]any{{"directory": root, "file": "main.cpp", "arguments": []string{"clang++", `-DHEADER="value.h"`, "main.cpp"}}})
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
		edges, err := s.IncomingEdges("file", id, "includes_compiler_macro_direct")
		if err != nil || len(edges) != want {
			t.Fatalf("got %+v %v, want %d", edges, err, want)
		}
	}
	assert(1)
	if err := os.WriteFile(filepath.Join(root, "neutral.h"), []byte("#define HEADER \"other.h\"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	assert(0)
	if err := os.WriteFile(filepath.Join(root, "neutral.h"), []byte("struct Neutral {};\n"), 0644); err != nil {
		t.Fatal(err)
	}
	assert(1)
}

func TestCppCompilerMacroPragmaBarrier(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{"main.cpp": "_Pragma(\"pop_macro(\\\"HEADER\\\")\")\n#include HEADER\n", "value.h": "int value;\n"}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
	}
	b, err := json.Marshal([]map[string]any{{"directory": root, "file": "main.cpp", "arguments": []string{"clang++", `-DHEADER="value.h"`, "main.cpp"}}})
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
	id, err := s.FileID("value.h")
	if err != nil {
		t.Fatal(err)
	}
	edges, err := s.IncomingEdges("file", id, "includes_compiler_macro", "includes_compiler_macro_direct")
	if err != nil || len(edges) != 0 {
		t.Fatalf("unsafe edge: %+v %v", edges, err)
	}
}

func TestCppExplicitCleanSystemPathsAndShadow(t *testing.T) {
	root := t.TempDir()
	for name, body := range map[string]string{"main.cpp": "#include <choice.h>\n", "second/choice.h": "int target;\n"} {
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
	db, err := json.Marshal([]map[string]any{{"directory": root, "file": "main.cpp", "arguments": []string{"/usr/bin/env", "-i", "clang++", "-nostdinc", "-isystem", "first", "-isystem", "second", "main.cpp"}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "compile_commands.json"), db, 0644); err != nil {
		t.Fatal(err)
	}
	opt := Options{Ignore: []string{"first/**"}}
	s := openStore(t)
	check := func(want int) {
		t.Helper()
		if _, err := IndexWithOptions(s, root, opt); err != nil {
			t.Fatal(err)
		}
		id, err := s.FileID("second/choice.h")
		if err != nil {
			t.Fatal(err)
		}
		edges, err := s.IncomingEdges("file", id, "includes_system")
		if err != nil || len(edges) != want {
			t.Fatalf("edges %+v, %v, want %d", edges, err, want)
		}
	}
	before, err := SignatureWithOptions(root, opt)
	if err != nil {
		t.Fatal(err)
	}
	check(1)
	if err := os.WriteFile(filepath.Join(root, "first/choice.h"), []byte("int shadow;\n"), 0644); err != nil {
		t.Fatal(err)
	}
	after, err := SignatureWithOptions(root, opt)
	if err != nil || after == before {
		t.Fatalf("shadow signature %d, %v, before %d", after, err, before)
	}
	check(0)
}
