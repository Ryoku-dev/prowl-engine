package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestWorkerRubyMethodOwners(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	source := "module Outer\n  def shared; end\n  class Inner\n    def shared; end\n  end\nend\nclass Other::Scoped\n  def shared; end\nend\n"
	if err := os.WriteFile(filepath.Join(root, "a.rb"), []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	w := newWorker()
	defer w.close()
	result, err := w.query(context.Background(), request{Root: root, State: state, Operation: "find", Query: "shared"})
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
	parents := map[string]bool{}
	for _, hit := range hits {
		if hit.Name == "shared" {
			parents[hit.Parent] = true
		}
	}
	for _, parent := range []string{"Outer", "Inner", "Other::Scoped"} {
		if !parents[parent] {
			t.Errorf("missing parent %q in find response: %s", parent, result.Result)
		}
	}
	for _, tc := range []struct{ query, parent string }{{"Outer::shared", "Outer"}, {"Outer::Inner::shared", "Inner"}, {"Other::Scoped::shared", "Other::Scoped"}} {
		qualified, err := w.query(context.Background(), request{Root: root, State: state, Operation: "find", Query: tc.query})
		if err != nil {
			t.Fatal(err)
		}
		var matched []struct {
			Name   string `json:"name"`
			Parent string `json:"parent"`
		}
		if err := json.Unmarshal(qualified.Result, &matched); err != nil {
			t.Fatal(err)
		}
		if len(matched) != 1 || matched[0].Name != "shared" || matched[0].Parent != tc.parent {
			t.Errorf("qualified find %q: %s", tc.query, qualified.Result)
		}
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
	if len(owners) != 3 || owners[0] != "Outer" || owners[1] != "Inner" || owners[2] != "Other::Scoped" {
		t.Fatalf("owners: %v", owners)
	}
}
