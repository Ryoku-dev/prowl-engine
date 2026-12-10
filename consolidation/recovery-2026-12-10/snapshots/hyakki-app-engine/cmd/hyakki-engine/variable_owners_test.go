package main

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

func TestWorkerIndexesValueOwners(t *testing.T) {
	for _, tc := range []struct{ lang, file, source, name string }{
		{"java", "a.java", "class Outer {\n int value;\n class Inner {\n int value;\n }\n}\n", "value"},
		{"kotlin", "a.kt", "class Outer {\n val value=1\n class Inner {\n val value=2\n }\n}\n", "value"},
		{"kotlin_same_line", "a.kt", "class Outer { val value=1; class Inner { val value=2 } }", "value"},
		{"kotlin_incomplete_neighbor", "a.kt", "class Outer { val value=1; class Inner { val value=2 } }\nval unfinished =", "value"},
		{"kotlin_constructor", "a.kt", "class Outer(val value: Int) { class Inner(val value: Int) }", "value"},
		{"php", "a.php", "<?php\nclass Outer {\n public $value;\n}\nclass Inner {\n public $value;\n}\n", "value"},
		{"ruby", "a.rb", "class Outer\n VALUE=1\n class Inner\n VALUE=2\n end\nend\n", "VALUE"},
		{"python", "a.py", "class Outer:\n    value = 1\n    class Inner:\n        value = 2\n", "value"},
		{"csharp", "a.cs", "class Outer {\n int value;\n class Inner {\n int value;\n }\n}\n", "value"},
		{"typescript", "a.ts", "class Outer { value = 1; }\nclass Inner { value = 2; }", "value"},
		{"tsx", "a.tsx", "interface Outer { value: number; }\ninterface Inner { value: number; }", "value"},
		{"typescript_namespace", "a.ts", "namespace Outer { export const value = 1; }\nnamespace Inner { export const value = 2; }", "value"},
		{"typescript_namespace_destructure", "a.ts", "namespace Outer { export const { source: value } = data; } namespace Inner { export const { value } = data; }", "value"},
		{"tsx_namespace_destructure", "a.tsx", "namespace Outer { export const [value] = data; } namespace Inner { export const [value] = data; }", "value"},
	} {
		t.Run(tc.lang, func(t *testing.T) {
			root, state := t.TempDir(), t.TempDir()
			if err := os.WriteFile(filepath.Join(root, tc.file), []byte(tc.source), 0600); err != nil {
				t.Fatal(err)
			}
			w := newWorker()
			defer w.close()
			if _, err := w.query(context.Background(), request{Root: root, State: state, Operation: "find", Query: tc.name}); err != nil {
				t.Fatal(err)
			}
			db, err := sql.Open("sqlite3", "file:"+filepath.Join(state, "index.db")+"?mode=ro")
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			rows, err := db.Query(`SELECT parent.name FROM symbols child JOIN symbols parent ON parent.id=child.parent_id WHERE child.name=? ORDER BY child.start_line, child.id`, tc.name)
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			var parents []string
			for rows.Next() {
				var p string
				if err := rows.Scan(&p); err != nil {
					t.Fatal(err)
				}
				parents = append(parents, p)
			}
			if err := rows.Err(); err != nil {
				t.Fatal(err)
			}
			if len(parents) != 2 || parents[0] != "Outer" || parents[1] != "Inner" {
				t.Fatalf("parents: %v", parents)
			}
		})
	}
}
