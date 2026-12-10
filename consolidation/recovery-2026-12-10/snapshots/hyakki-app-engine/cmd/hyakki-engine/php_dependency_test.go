package main

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

func TestWorkerPHPDirectoryIncludeUsesSibling(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	for name, contents := range map[string]string{"app/main.php": "<?php require __DIR__ . '/helpers.php';", "app/helpers.php": "<?php function siblingHelper() {}", "helpers.php": "<?php function rootHelper() {}"} {
		file := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	w := newWorker()
	defer w.close()
	if _, err := w.query(context.Background(), request{Root: root, State: state, Operation: "find", Query: "siblingHelper"}); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite3", "file:"+filepath.Join(state, "index.db")+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var target string
	err = db.QueryRow(`SELECT dst.rel_path FROM edges e JOIN files src ON src.id=e.file_id JOIN files dst ON dst.id=e.dst_id WHERE e.kind='includes_relative' AND e.dst_type='file' AND e.resolved=1 AND src.rel_path='app/main.php'`).Scan(&target)
	if err != nil || target != "app/helpers.php" {
		t.Fatalf("include target %q, err %v", target, err)
	}
}
