package index

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/neur0map/prowl/internal/query"
)

func TestPythonFromImportsContributeToTransitiveImpact(t *testing.T) {
	root := t.TempDir()
	for name, content := range map[string]string{
		"pkg/service.py": "def save():\n    pass\n",
		"pkg/api.py":     "from . import service as svc\nsvc.save()\n",
		"main.py":        "from pkg import api\n",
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

func TestPythonFromCurrentPackageDependsOnInitializer(t *testing.T) {
	root := t.TempDir()
	for name, content := range map[string]string{
		"pkg/__init__.py": "value = 1\n",
		"pkg/client.py":   "from . import value\nprint(value)\n",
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
	impact, err := query.New(s).BlastRadius("pkg/__init__.py")
	if err != nil {
		t.Fatal(err)
	}
	for _, dep := range impact {
		if dep.File == "pkg/client.py" {
			return
		}
	}
	t.Fatalf("missing package initializer dependent: %+v", impact)
}
