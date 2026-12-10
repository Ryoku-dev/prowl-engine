package store

import (
	"database/sql"
	"path/filepath"
	"testing"
)

func TestDeletingReceiverTypePreservesMethodInAnotherFile(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	owner, err := s.UpsertFile(File{RelPath: "owner.go", Lang: "go", Hash: "a", Size: 1})
	if err != nil {
		t.Fatal(err)
	}
	method, err := s.UpsertFile(File{RelPath: "method.go", Lang: "go", Hash: "b", Size: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.ReplaceFileGraph(owner, []Symbol{{Name: "Owner", Kind: "type", StartLine: 1, EndLine: 1}}, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	if err = s.ReplaceFileGraph(method, []Symbol{{Name: "Method", Kind: "method", StartLine: 1, EndLine: 1}}, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	_, err = s.db.Exec(`UPDATE symbols SET parent_id=(SELECT id FROM symbols WHERE file_id=?) WHERE file_id=?`, owner, method)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.DeleteFileByPath("owner.go"); err != nil {
		t.Fatal(err)
	}
	var name string
	var parent sql.NullInt64
	if err = s.db.QueryRow(`SELECT name, parent_id FROM symbols WHERE file_id=?`, method).Scan(&name, &parent); err != nil {
		t.Fatal(err)
	}
	if name != "Method" || parent.Valid {
		t.Fatalf("method=%q parent=%v", name, parent)
	}
}
