package query

import (
	"github.com/neur0map/prowl/internal/index"
	"github.com/neur0map/prowl/internal/store"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDefinitionFindsGoStructField(t *testing.T) {
	root := t.TempDir()
	src := "package p\ntype Config struct {\n Timeout int\n}\n"
	if e := os.WriteFile(filepath.Join(root, "config.go"), []byte(src), 0644); e != nil {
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
	d, e := New(s).Definition(root, "Config.Timeout")
	if e != nil || d.Kind != "field" || !strings.Contains(d.Code, "Timeout int") {
		t.Fatalf("definition=%+v err=%v", d, e)
	}
}
