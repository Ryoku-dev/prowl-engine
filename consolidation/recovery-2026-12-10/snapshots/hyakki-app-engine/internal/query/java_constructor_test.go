package query

import (
	"github.com/neur0map/prowl/internal/index"
	"github.com/neur0map/prowl/internal/store"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDefinitionFindsJavaConstructor(t *testing.T) {
	root := t.TempDir()
	src := "class Client {\n  Client(int port) { this.port = port; }\n  int port;\n}\n"
	if e := os.WriteFile(filepath.Join(root, "Client.java"), []byte(src), 0644); e != nil {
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
	d, e := New(s).Definition(root, "Client.Client")
	if e != nil || d.Kind != "method" || !strings.Contains(d.Code, "Client(int port)") {
		t.Fatalf("definition=%+v, %v", d, e)
	}
}
