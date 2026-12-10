package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestEphemeralNonSemanticQueriesRemainAvailable(t *testing.T) {
	root := t.TempDir()
	source := []byte("package main\nfunc Lantern() int { return 42 }\nfunc main() { Lantern() }\n")
	if err := os.WriteFile(filepath.Join(root, "main.go"), source, 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("git", "init", "-q", root)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Skipf("git unavailable: %s %v", out, err)
	}
	for _, tc := range []struct{ op, query, want string }{
		{"find", "Lantern", "Lantern"},
		{"definition", "Lantern", "Lantern"},
		{"references", "Lantern", "main.go"},
		{"outline", "main.go", "Lantern"},
		{"callers", "main.go", ""}, {"callees", "main.go", ""},
		{"impact", "main.go", "main.go"}, {"entrypoints", "main.go", ""},
		{"tests", "main.go", ""}, {"overview", "", `"files":1`},
		{"changed", "", "main.go"}, {"wip", "", "main.go"},
	} {
		t.Run(tc.op, func(t *testing.T) {
			req := request{Root: root, Operation: tc.op, Query: tc.query}
			if tc.op == "references" {
				req.EphemeralCursorKey = strings.Repeat("ab", 32)
			}
			got, err := runEphemeral(context.Background(), req)
			if err != nil {
				t.Fatalf("%s: %v", tc.op, err)
			}
			if !json.Valid(got.Result) || (tc.want != "" && !bytes.Contains(got.Result, []byte(tc.want))) {
				t.Fatalf("unexpected %s result: %s", tc.op, got.Result)
			}
		})
	}
}
