package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestWorkerPythonDefinitionOwners(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	source := "class Outer:\n    def shared(self): pass\n    class Inner:\n        def shared(self): pass\n"
	if err := os.WriteFile(filepath.Join(root, "a.py"), []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	w := newWorker()
	defer w.close()
	if _, err := w.query(context.Background(), request{Root: root, State: state, Operation: "find", Query: "shared"}); err != nil {
		t.Fatal(err)
	}
	result, err := w.query(context.Background(), request{Root: root, State: state, Operation: "find", Query: "Inner.shared"})
	if err != nil {
		t.Fatal(err)
	}
	var hits []struct {
		Name   string `json:"name"`
		Parent string `json:"parent"`
	}
	if err := json.Unmarshal(result.Result, &hits); err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || hits[0].Name != "shared" || hits[0].Parent != "Inner" {
		t.Fatalf("qualified Python lookup: %s", result.Result)
	}
	qualified, err := w.query(context.Background(), request{Root: root, State: state, Operation: "find", Query: "Outer.Inner.shared"})
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(qualified.Result, &hits); err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || hits[0].Name != "shared" || hits[0].Parent != "Inner" {
		t.Fatalf("nested qualified Python lookup: %s", qualified.Result)
	}
	db, err := sql.Open("sqlite3", "file:"+filepath.Join(state, "index.db")+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.Query(`SELECT parent.name FROM symbols child JOIN symbols parent ON parent.id=child.parent_id WHERE child.name='shared' ORDER BY child.start_line`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var owners []string
	for rows.Next() {
		var owner string
		if err := rows.Scan(&owner); err != nil {
			t.Fatal(err)
		}
		owners = append(owners, owner)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(owners) != 2 || owners[0] != "Outer" || owners[1] != "Inner" {
		t.Fatalf("owners: %v", owners)
	}
}
