package index

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"github.com/neur0map/prowl/internal/store"
)

func TestSameLineOwnersAreLinkedBySourcePosition(t *testing.T) {
	cases := []struct{ file, source string }{
		{"owners.java", `class A { static class Owner { int first; } } class B { static class Owner { int second; } }`},
		{"owners.cpp", `struct A { struct Owner { int first; }; }; struct B { struct Owner { int second; }; };`},
		{"owners.rb", `class A; class Owner; FIRST = 1; end; end; class B; class Owner; SECOND = 2; end; end`},
	}
	for _, tc := range cases {
		t.Run(tc.file, func(t *testing.T) {
			root := t.TempDir()
			if err := os.WriteFile(filepath.Join(root, tc.file), []byte(tc.source), 0600); err != nil {
				t.Fatal(err)
			}
			dbPath := filepath.Join(t.TempDir(), "index.db")
			s, err := store.Open(dbPath)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := Index(s, root, nil); err != nil {
				s.Close()
				t.Fatal(err)
			}
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			db, err := sql.Open("sqlite3", dbPath)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			rows, err := db.Query(`SELECT child.name, child.parent_id FROM symbols child WHERE lower(child.name) IN ('first','second')`)
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			got := make(map[string]sql.NullInt64)
			for rows.Next() {
				var name string
				var parent sql.NullInt64
				if err := rows.Scan(&name, &parent); err != nil {
					t.Fatal(err)
				}
				got[name] = parent
			}
			if err := rows.Err(); err != nil {
				t.Fatal(err)
			}
			if len(got) != 2 {
				t.Fatalf("found %d fields, want 2", len(got))
			}
			if err := rows.Close(); err != nil {
				t.Fatal(err)
			}
			owners, err := db.Query(`SELECT id FROM symbols WHERE name='Owner' ORDER BY id`)
			if err != nil {
				t.Fatal(err)
			}
			defer owners.Close()
			var ids []int64
			for owners.Next() {
				var id int64
				if err := owners.Scan(&id); err != nil {
					t.Fatal(err)
				}
				ids = append(ids, id)
			}
			if err := owners.Err(); err != nil {
				t.Fatal(err)
			}
			if len(ids) != 2 {
				t.Fatalf("owners: %v", ids)
			}
			first, second := got["first"], got["second"]
			if tc.file == "owners.rb" {
				first, second = got["FIRST"], got["SECOND"]
			}
			if !first.Valid || !second.Valid || first.Int64 != ids[0] || second.Int64 != ids[1] {
				t.Fatalf("wrong owner links: fields=%v owners=%v", got, ids)
			}
		})
	}
}
