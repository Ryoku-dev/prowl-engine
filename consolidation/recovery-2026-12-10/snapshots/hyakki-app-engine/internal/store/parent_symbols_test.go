package store

import (
	"database/sql"
	"path/filepath"
	"testing"
)

func TestParentLinksSameNameSymbolsToTheirOwnOwner(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	id, err := s.UpsertFile(File{RelPath: "app.java", Lang: "java", Hash: "h", Size: 100})
	if err != nil {
		t.Fatal(err)
	}
	syms := []Symbol{{Name: "A", Kind: "class", StartLine: 1, EndLine: 10}, {Name: "value", Kind: "variable", ParentName: "A", StartLine: 2, EndLine: 2}, {Name: "B", Kind: "class", StartLine: 4, EndLine: 8}, {Name: "value", Kind: "variable", ParentName: "B", StartLine: 5, EndLine: 5}}
	if err := s.ReplaceFileGraph(id, syms, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	rows, err := s.db.Query(`SELECT child.start_line, parent.name FROM symbols child LEFT JOIN symbols parent ON child.parent_id=parent.id WHERE child.name='value' ORDER BY child.start_line`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	got := map[int]string{}
	for rows.Next() {
		var line int
		var parent string
		if err := rows.Scan(&line, &parent); err != nil {
			t.Fatal(err)
		}
		got[line] = parent
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if got[2] != "A" || got[5] != "B" {
		t.Fatalf("wrong parents: %v", got)
	}
}

func TestAmbiguousSameLineParentIsNotGuessed(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	id, err := s.UpsertFile(File{RelPath: "a.java", Lang: "java", Hash: "h", Size: 100})
	if err != nil {
		t.Fatal(err)
	}
	syms := []Symbol{{Name: "Owner", Kind: "class", StartLine: 1, EndLine: 1}, {Name: "Owner", Kind: "class", StartLine: 1, EndLine: 1}, {Name: "value", Kind: "variable", ParentName: "Owner", StartLine: 1, EndLine: 1}}
	if err := s.ReplaceFileGraph(id, syms, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	var parent sql.NullInt64
	if err := s.db.QueryRow(`SELECT parent_id FROM symbols WHERE name='value'`).Scan(&parent); err != nil {
		t.Fatal(err)
	}
	if parent.Valid {
		t.Fatalf("ambiguous parent was guessed: %v", parent)
	}
}
