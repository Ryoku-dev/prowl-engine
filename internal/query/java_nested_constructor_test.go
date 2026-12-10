package query

import (
	"github.com/neur0map/prowl/internal/index"
	"github.com/neur0map/prowl/internal/store"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDefinitionFindsNestedJavaConstructor(t *testing.T) {
	root := t.TempDir()
	src := "class Outer { class Inner { Inner(int x) { System.out.println(x); } } }\n"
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
	d, e := New(s).Definition(root, "Outer.Inner.Inner")
	if e != nil || !strings.Contains(d.Code, "Inner(int x)") {
		t.Fatalf("def %+v %v", d, e)
	}
}
