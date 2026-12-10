package query

import (
	"github.com/neur0map/prowl/internal/index"
	"github.com/neur0map/prowl/internal/store"
	"os"
	"path/filepath"
	"testing"
)

func TestJavaInitializerLocalClassIsNotOwned(t *testing.T) {
	root := t.TempDir()
	src := "class Outer {\n static { class Local { Local() {} } }\n class Inner { Inner() {} }\n}\n"
	if e := os.WriteFile(filepath.Join(root, "Outer.java"), []byte(src), 0644); e != nil {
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
	for name, want := range map[string]int{"Local": 0, "Inner": 1} {
		hits, e := s.SymbolsByOwnerAndName("Outer", name, ".", 50)
		if e != nil || len(hits) != want {
			t.Errorf("%s owners=%+v err=%v", name, hits, e)
		}
	}
}
