package index

import (
	"os"
	"path/filepath"
	"testing"
)

func TestIndexGoEmbeddedFieldsAfterUpgrade(t *testing.T) {
	dir := t.TempDir()
	src := "package example\ntype C struct { *pkg.Box[int]; io.Reader; Named string }\n"
	if err := os.WriteFile(filepath.Join(dir, "fields.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	s := openStore(t)
	if _, err := Index(s, dir, nil); err != nil {
		t.Fatal(err)
	}
	fileID, err := s.FileID("fields.go")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceFileGraph(fileID, nil, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.SetMeta("index_version", "older-build"); err != nil {
		t.Fatal(err)
	}
	if sum, err := Index(s, dir, nil); err != nil || sum.Parsed != 1 {
		t.Fatalf("upgrade reindex: %+v, %v", sum, err)
	}
	for _, name := range []string{"Box", "Reader", "Named"} {
		if hits, err := s.SymbolsByOwnerAndName("C", name, ".", 10); err != nil || len(hits) != 1 {
			t.Errorf("field %s after upgrade: %+v, %v", name, hits, err)
		}
	}
}
