package index

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"github.com/neur0map/prowl/internal/store"
)

func TestGoReceiverUpgradeReindexesSameBinary(t *testing.T) {
	root := t.TempDir()
	for name, data := range map[string]string{"type.go": "package example\ntype Cache struct{}\n", "method.go": "package example\nfunc (*Cache) Scan() {}\n"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	dbPath := filepath.Join(t.TempDir(), "index.db")
	s, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Index(s, root, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite3", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE meta SET value='7' WHERE key='schema_version';`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	summary, err := Index(s, root, nil)
	if err != nil {
		t.Fatal(err)
	}
	if summary.Parsed != 2 {
		t.Fatalf("expected reparse of both unchanged files after migration, got %+v", summary)
	}
	db, err = sql.Open("sqlite3", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var owner string
	if err := db.QueryRow(`SELECT parent.name FROM symbols child JOIN symbols parent ON parent.id=child.parent_id WHERE child.name='Scan'`).Scan(&owner); err != nil {
		t.Fatal(err)
	}
	if owner != "Cache" {
		t.Fatalf("owner=%q", owner)
	}
}
