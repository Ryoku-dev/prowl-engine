package query

import (
	"github.com/neur0map/prowl/internal/index"
	"github.com/neur0map/prowl/internal/store"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDefinitionFindsJavaCompactRecordConstructor(t *testing.T) {
	root := t.TempDir()
	src := "record Point(int x, int y) {\n Point { if (x < 0) throw new IllegalArgumentException(); }\n Point(int x) { this(x, 0); }\n}\n"
	if e := os.WriteFile(filepath.Join(root, "Point.java"), []byte(src), 0644); e != nil {
		t.Fatal(e)
	}
	s, e := store.Open(filepath.Join(t.TempDir(), "i.db"))
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	if _, e = index.Index(s, root, nil); e != nil {
		t.Fatal(e)
	}
	hits, e := s.SymbolsByOwnerAndName("Point", "Point", ".", 50)
	if e != nil || len(hits) != 2 {
		t.Fatalf("constructors %+v %v", hits, e)
	}
	d, e := New(s).Definition(root, "Point.Point")
	if e != nil || !strings.Contains(d.Code, "if (x < 0)") {
		t.Fatalf("definition %+v %v", d, e)
	}
}
