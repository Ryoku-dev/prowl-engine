package index

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/neur0map/prowl/internal/query"
)

func TestPythonAliasedImportContributesToTransitiveImpact(t *testing.T) {
	root := t.TempDir()
	for name, content := range map[string]string{
		"pkg/service.py": "def save():\n    pass\n",
		"pkg/api.py":     "import pkg.service as service\nservice.save()\n",
		"main.py":        "import pkg.api as api\n",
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
	impact, err := query.New(s).BlastRadius("pkg/service.py")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, dep := range impact {
		got[dep.File] = true
	}
	if !got["pkg/api.py"] || !got["main.py"] {
		t.Fatalf("missing transitive dependents: %+v", impact)
	}
}
