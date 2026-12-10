package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestWorkerFindModuleValues(t *testing.T) {
	for _, tc := range []struct{ lang, file, source, name, kind string }{
		{"python", "app.py", "LIMIT = 73\n", "LIMIT", "variable"},
		{"python underscore", "app.py", "_ = 1\n", "_", "variable"},
		{"javascript underscore", "app.js", "const { x: _ } = obj;", "_", "variable"},
		{"python tuple", "app.py", "FIRST, SECOND = 1, 2\n", "SECOND", "variable"},
		{"rust", "lib.rs", "pub const LIMIT: usize = 73;", "LIMIT", "constant"},
		{"javascript", "app.js", "export let pending;", "pending", "variable"},
		{"typescript", "app.ts", "export let pending: number;", "pending", "variable"},
		{"typescript pattern", "app.ts", "export const {item: renamed} = object;", "renamed", "variable"},
	} {
		t.Run(tc.lang, func(t *testing.T) {
			root, state := t.TempDir(), t.TempDir()
			if err := os.WriteFile(filepath.Join(root, tc.file), []byte(tc.source), 0600); err != nil {
				t.Fatal(err)
			}
			w := newWorker()
			defer w.close()
			result, err := w.query(context.Background(), request{Root: root, State: state, Operation: "find", Query: tc.name})
			if err != nil {
				t.Fatal(err)
			}
			var hits []struct {
				Name string `json:"name"`
				Kind string `json:"kind"`
				File string `json:"file"`
			}
			if err := json.Unmarshal(result.Result, &hits); err != nil {
				t.Fatal(err)
			}
			for _, hit := range hits {
				if hit.Name == tc.name && hit.Kind == tc.kind && hit.File == tc.file {
					return
				}
			}
			t.Fatalf("missing symbol: %s", result.Result)
		})
	}
}

func TestWorkerFindPythonModuleControlFlow(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	src := "if True:\n    CONDITIONAL = 1\n    for ITEM in []:\n        NESTED = 2\nwith open('x') as HANDLE:\n    pass\nclass Example:\n    CLASS_ONLY = 3\ndef f():\n    FUNCTION_ONLY = 4\n"
	if err := os.WriteFile(filepath.Join(root, "app.py"), []byte(src), 0600); err != nil {
		t.Fatal(err)
	}
	w := newWorker()
	defer w.close()
	for _, tc := range []struct {
		name string
		want bool
	}{{"CONDITIONAL", true}, {"ITEM", true}, {"NESTED", true}, {"HANDLE", true}, {"CLASS_ONLY", true}, {"FUNCTION_ONLY", false}} {
		t.Run(tc.name, func(t *testing.T) {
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
				t.Fatalf("found %v want %v: %s", found, tc.want, result.Result)
			}
		})
	}
}
