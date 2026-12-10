package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestWorkerFindCppMacros(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "limits.h"), []byte("#define MAX_LIMIT 73\n#define CLAMP(x) (x)\n"), 0600); err != nil {
		t.Fatal(err)
	}
	w := newWorker()
	defer w.close()
	for _, name := range []string{"MAX_LIMIT", "CLAMP"} {
		result, err := w.query(context.Background(), request{Root: root, State: state, Operation: "find", Query: name})
		if err != nil {
			t.Fatal(err)
		}
		var hits []struct{ Name, Kind, File string }
		if err := json.Unmarshal(result.Result, &hits); err != nil {
			t.Fatal(err)
		}
		found := false
		for _, hit := range hits {
			if hit.Name == name && hit.Kind == "macro" && hit.File == "limits.h" {
				found = true
			}
		}
		if !found {
			t.Fatalf("missing %s: %s", name, result.Result)
		}
	}
}

func TestWorkerFindCppConstantConditions(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "conditions.cpp"), []byte("#if 0\nint HIDDEN_LIMIT = 1;\n#else\nint ACTIVE_LIMIT = 73;\n#endif\n#if 0 && FEATURE\nint HIDDEN_LOGIC = 1;\n#else\nint ACTIVE_LOGIC = 2;\n#endif\n"), 0600); err != nil {
		t.Fatal(err)
	}
	w := newWorker()
	defer w.close()
	for _, tc := range []struct {
		name string
		want bool
	}{{"HIDDEN_LIMIT", false}, {"ACTIVE_LIMIT", true}, {"HIDDEN_LOGIC", false}, {"ACTIVE_LOGIC", true}} {
		result, err := w.query(context.Background(), request{Root: root, State: state, Operation: "find", Query: tc.name})
		if err != nil {
			t.Fatal(err)
		}
		var hits []struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal(result.Result, &hits); err != nil {
			t.Fatal(err)
		}
		found := false
		for _, hit := range hits {
			if hit.Name == tc.name {
				found = true
			}
		}
		if found != tc.want {
			t.Fatalf("find %s: %s", tc.name, result.Result)
		}
	}
}
