package index

import (
	"os"
	"path/filepath"
	"testing"
)

func TestIndexPythonNamedExpressionsAfterUpgrade(t *testing.T) {
	dir := t.TempDir()
	source := `if (match := find()):
    pass
items = [x for x in values if (last := x)]
class First:
    if (field := find()):
        pass
class Second:
    if (field := find()):
        pass
def helper():
    if (local := find()):
        pass
`
	if err := os.WriteFile(filepath.Join(dir, "sample.py"), []byte(source), 0o644); err != nil {
		t.Fatal(err)
	}
	s := openStore(t)
	if _, err := Index(s, dir, nil); err != nil {
		t.Fatal(err)
	}
	id, err := s.FileID("sample.py")
	if err != nil {
		t.Fatal(err)
	}
	// Simulate an old, incomplete index retaining the original file hash.
	if err := s.ReplaceFileGraph(id, nil, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.SetMeta("index_version", "older-build"); err != nil {
		t.Fatal(err)
	}
	if sum, err := Index(s, dir, nil); err != nil || sum.Parsed != 1 {
		t.Fatalf("upgrade reindex: %+v, %v", sum, err)
	}
	for _, name := range []string{"match", "last"} {
		if hits, err := s.SymbolsByName(name, 10); err != nil || len(hits) != 1 {
			t.Errorf("module symbol %s: %+v, %v", name, hits, err)
		}
	}
	for _, owner := range []string{"First", "Second"} {
		if hits, err := s.SymbolsByOwnerAndName(owner, "field", ".", 10); err != nil || len(hits) != 1 {
			t.Errorf("%s.field: %+v, %v", owner, hits, err)
		}
	}
	for _, name := range []string{"local", "x"} {
		if hits, err := s.SymbolsByName(name, 10); err != nil || len(hits) != 0 {
			t.Errorf("unexpected local %s: %+v, %v", name, hits, err)
		}
	}
}
