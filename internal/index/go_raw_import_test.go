package index

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/neur0map/prowl/internal/query"
)

func TestGoRawStringImportContributesToImpact(t *testing.T) {
	root := t.TempDir()
	for name, content := range map[string]string{"go.mod": "module example.com/app\ngo 1.23\n", "pkg/service.go": "package pkg\nfunc Save() {}\n", "main.go": "package main\nimport `example.com/app/pkg`\nfunc main() { pkg.Save() }\n"} {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	s := openStore(t)
	if _, err := Index(s, root, nil); err != nil {
		t.Fatal(err)
	}
	impact, err := query.New(s).BlastRadius("pkg/service.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, dep := range impact {
		if dep.File == "main.go" {
			return
		}
	}
	t.Fatalf("raw import missing from impact: %+v", impact)
}
