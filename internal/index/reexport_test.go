package index

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/neur0map/prowl/internal/query"
)

func TestReexportContributesToTransitiveImpact(t *testing.T) {
	root := t.TempDir()
	for name, content := range map[string]string{
		"src/value.ts": "export const value = 1;\n",
		"src/index.ts": "export { value } from './value';\n",
		"src/app.ts":   "import { value } from './index';\nconsole.log(value);\n",
	} {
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
	impact, err := query.New(s).BlastRadius("src/value.ts")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, dep := range impact {
		got[dep.File] = true
	}
	if !got["src/index.ts"] || !got["src/app.ts"] {
		t.Fatalf("missing transitive dependents: %+v", impact)
	}
}
