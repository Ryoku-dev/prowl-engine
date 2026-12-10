package query

import (
	"github.com/neur0map/prowl/internal/index"
	"github.com/neur0map/prowl/internal/store"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDefinitionResolvesNamespacedClassMethod(t *testing.T) {
	for _, namespace := range []string{"Outer", "Outer.Inner"} {
		t.Run(namespace, func(t *testing.T) {
			root := t.TempDir()
			src := "namespace " + namespace + " { export class Client { save() { return 73 } } }\nclass Client { save() { return 99 } }\n"
			if err := os.WriteFile(filepath.Join(root, "a.ts"), []byte(src), 0644); err != nil {
				t.Fatal(err)
			}
			s, e := store.Open(filepath.Join(t.TempDir(), "i.db"))
			if e != nil {
				t.Fatal(e)
			}
			defer s.Close()
			if _, e = index.Index(s, root, nil); e != nil {
				t.Fatal(e)
			}
			def, e := New(s).Definition(root, namespace+".Client.save")
			if e != nil || !strings.Contains(def.Code, "73") {
				t.Fatalf("%+v %v", def, e)
			}
		})
	}
}
