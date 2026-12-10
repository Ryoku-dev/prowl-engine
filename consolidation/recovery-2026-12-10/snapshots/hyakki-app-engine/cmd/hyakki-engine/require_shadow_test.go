package main

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

func TestWorkerRequireParameterShadow(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "app.js"), []byte("require('./real'); function f(require) { require('./fake') } function g() { require('./fake'); let require = loader; }"), 0600); err != nil {
		t.Fatal(err)
	}
	w := newWorker()
	defer w.close()
	if _, err := w.query(context.Background(), request{Root: root, State: state, Operation: "find", Query: "f"}); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite3", "file:"+filepath.Join(state, "index.db")+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var real, fake int
	if err := db.QueryRow("SELECT count(*) FILTER (WHERE raw='./real'), count(*) FILTER (WHERE raw='./fake') FROM edges WHERE kind='includes'").Scan(&real, &fake); err != nil {
		t.Fatal(err)
	}
	if real != 1 || fake != 0 {
		t.Fatalf("require edges: real=%d fake=%d", real, fake)
	}
}
