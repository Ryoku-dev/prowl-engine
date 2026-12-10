package query

import (
	"fmt"
	"github.com/neur0map/prowl/internal/index"
	"github.com/neur0map/prowl/internal/store"
	"os"
	"path/filepath"
	"testing"
)

func TestDefinitionRanksQualifiedMatchesBeyondSearchLimit(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "third_party"), 0755); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 51; i++ {
		if err := os.WriteFile(filepath.Join(root, "third_party", fmt.Sprintf("x%02d.ts", i)), []byte("class Client { save() { return 1 } }\n"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "zzz.ts"), []byte("class Client { save() { return 73 } }\n"), 0644); err != nil {
		t.Fatal(err)
	}
	s, err := store.Open(filepath.Join(t.TempDir(), "i.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err = index.Index(s, root, nil); err != nil {
		t.Fatal(err)
	}
	def, err := New(s).Definition(root, "Client.save")
	if err != nil {
		t.Fatal(err)
	}
	if def.File != "zzz.ts" {
		t.Fatalf("definition = %+v", def)
	}
}
