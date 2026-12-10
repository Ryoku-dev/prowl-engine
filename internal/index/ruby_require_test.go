package index

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/neur0map/prowl/internal/query"
)

func TestRubyRelativeRequireUsesSourceDirectory(t *testing.T) {
	root := t.TempDir()
	for name, content := range map[string]string{
		"src/app.rb":    "require_relative 'helper'\n",
		"src/helper.rb": "class LocalHelper; end\n",
		"helper.rb":     "class OtherHelper; end\n",
	} {
		file := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(file), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	s := openStore(t)
	if _, err := Index(s, root, nil); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		want int
	}{{"src/helper.rb", 1}, {"helper.rb", 0}} {
		id, err := s.FileID(tc.name)
		if err != nil {
			t.Fatal(err)
		}
		edges, err := s.IncomingEdges("file", id)
		if err != nil || len(edges) != tc.want {
			t.Errorf("%s: got %+v (%v), want %d edges", tc.name, edges, err, tc.want)
		}
	}
	blast, err := query.New(s).BlastRadius("src/helper.rb")
	if err != nil || len(blast) != 1 || blast[0].File != "src/app.rb" {
		t.Fatalf("relative require impact = %+v, error %v", blast, err)
	}
}
