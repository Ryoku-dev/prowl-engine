package main

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

func TestWorkerPythonStubDependencies(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	for name, content := range map[string]string{"caller.py": "import helpers\n", "helpers.pyi": "def save() -> None: ...\n"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	w := newWorker()
	defer w.close()
	if _, err := w.query(context.Background(), request{Root: root, State: state, Operation: "find", Query: "save"}); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite3", "file:"+filepath.Join(state, "index.db")+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var count int
	err = db.QueryRow(`SELECT count(*) FROM edges e JOIN files src ON src.id=e.file_id JOIN files dst ON dst.id=e.dst_id WHERE e.kind='includes' AND e.dst_type='file' AND e.resolved=1 AND src.rel_path='caller.py' AND dst.rel_path='helpers.pyi'`).Scan(&count)
	if err != nil || count != 1 {
		t.Fatalf("stub dependency count %d, err %v", count, err)
	}
}
