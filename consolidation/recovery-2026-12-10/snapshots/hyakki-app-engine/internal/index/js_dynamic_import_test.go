package index

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/neur0map/prowl/internal/query"
)

func TestStaticModuleCallsContributeToImpact(t *testing.T) {
	root := t.TempDir()
	for name, contents := range map[string]string{
		"service.ts": "export const service = 1;\n",
		"sync.ts":    "const service = require('./service');\n",
		"async.tsx":  "const service = import('./service');\n",
		"entry.ts":   "import './async';\n",
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(contents), 0644); err != nil {
			t.Fatal(err)
		}
	}
	s := openStore(t)
	if _, err := Index(s, root, nil); err != nil {
		t.Fatal(err)
	}
	deps, err := query.New(s).BlastRadius("service.ts")
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	for _, dep := range deps {
		found[dep.File] = true
	}
	for _, name := range []string{"sync.ts", "async.tsx", "entry.ts"} {
		if !found[name] {
			t.Errorf("missing %s from impact: %+v", name, deps)
		}
	}
}
