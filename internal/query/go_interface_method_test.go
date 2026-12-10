package query

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neur0map/prowl/internal/index"
	"github.com/neur0map/prowl/internal/store"
)

func TestDefinitionFindsGoInterfaceMethod(t *testing.T) {
	root := t.TempDir()
	src := "package service\ntype Reader interface {\n Read(buffer []byte) (int, error)\n}\n"
	if err := os.WriteFile(filepath.Join(root, "reader.go"), []byte(src), 0644); err != nil {
		t.Fatal(err)
	}
	s, err := store.Open(filepath.Join(t.TempDir(), "i.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := index.Index(s, root, nil); err != nil {
		t.Fatal(err)
	}
	def, err := New(s).Definition(root, "Reader.Read")
	if err != nil || def.Kind != "method" || !strings.Contains(def.Code, "Read(buffer") {
		t.Fatalf("definition = %+v, %v", def, err)
	}
}
