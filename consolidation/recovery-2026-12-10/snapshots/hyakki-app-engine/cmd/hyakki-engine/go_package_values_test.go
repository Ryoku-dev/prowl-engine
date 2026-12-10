package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestWorkerFindGoPackageValues(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	src := "package sample\nconst NightjarCacheLimit = 73\nvar (\n First, Second = 1, 2\n)\nfunc f() { var hidden = 1; _ = hidden }\n"
	if err := os.WriteFile(filepath.Join(root, "sample.go"), []byte(src), 0600); err != nil {
		t.Fatal(err)
	}
	w := newWorker()
	defer w.close()
	for _, tc := range []struct {
		name, kind string
		want       bool
	}{{"NightjarCacheLimit", "constant", true}, {"First", "variable", true}, {"Second", "variable", true}, {"hidden", "", false}} {
		t.Run(tc.name, func(t *testing.T) {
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
				t.Fatalf("%s: %v", result.Result, err)
			}
			found := false
			for _, hit := range hits {
				if hit.Name == tc.name && hit.Kind == tc.kind && hit.File == "sample.go" {
					found = true
				}
			}
			if found != tc.want {
				t.Fatalf("found %v want %v: %s", found, tc.want, result.Result)
			}
		})
	}
}
