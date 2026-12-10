package index

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"github.com/neur0map/prowl/internal/store"
)

func TestGoReceiverOwnersAcrossPackagesAndReindex(t *testing.T) {
	root := t.TempDir()
	write := func(rel, data string) {
		t.Helper()
		path := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("a/type.go", "package shared\ntype Cache struct{}\n")
	write("a/method.go", "package shared\nfunc (*Cache) ScanA() {}\n")
	write("b/type.go", "package shared\ntype Cache struct{}\n")
	write("b/method.go", "package shared\nfunc (*Cache) ScanB() {}\n")
	write("a/external_test.go", "package shared_test\ntype Cache struct{}\nfunc (*Cache) ScanExternal() {}\n")
	write("c/type_linux.go", "package c\ntype Cache struct{}\n")
	write("c/method_windows.go", "package c\nfunc (*Cache) ScanConditional() {}\n")
	write("d/type.go", "//go:build windows\n\npackage d\ntype Cache struct{}\n")
	write("d/method.go", "package d\nfunc (*Cache) ScanTagged() {}\n")
	dbPath := filepath.Join(t.TempDir(), "index.db")
	s, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	db, err := sql.Open("sqlite3", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	index := func() {
		t.Helper()
		if _, err := Index(s, root, nil); err != nil {
			t.Fatal(err)
		}
	}
	check := func(name, ownerFile string) {
		t.Helper()
		var parent sql.NullString
		err := db.QueryRow(`SELECT f.rel_path FROM symbols child LEFT JOIN symbols parent ON parent.id=child.parent_id LEFT JOIN files f ON f.id=parent.file_id WHERE child.name=?`, name).Scan(&parent)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if parent.Valid != (ownerFile != "") || (parent.Valid && parent.String != ownerFile) {
			t.Fatalf("%s: parent %v, want %q", name, parent, ownerFile)
		}
	}
	index()
	check("ScanA", "a/type.go")
	check("ScanB", "b/type.go")
	check("ScanExternal", "a/external_test.go")
	check("ScanConditional", "")
	check("ScanTagged", "")
	write("a/type.go", "package shared\ntype Cache struct{ Size int }\n")
	index()
	check("ScanA", "a/type.go")
	check("ScanB", "b/type.go")
	check("ScanExternal", "a/external_test.go")
	if err := os.Remove(filepath.Join(root, "a/type.go")); err != nil {
		t.Fatal(err)
	}
	index()
	check("ScanA", "")
	check("ScanB", "b/type.go")
	check("ScanExternal", "a/external_test.go")
	write("a/type.go", "package shared\ntype Cache struct{}\n")
	index()
	check("ScanA", "a/type.go")
	check("ScanB", "b/type.go")
	check("ScanExternal", "a/external_test.go")
}

func TestGoConditionalReceiversUseOnlyUnambiguousUnconditionalOwners(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"base.go":              "package example\ntype Cache struct{}\ntype Duplicate struct{}\n",
		"method_linux.go":      "package example\nfunc (Cache) LinuxMethod() {}\nfunc (Duplicate) AmbiguousMethod() {}\n",
		"duplicate_windows.go": "package example\ntype Duplicate struct{}\n",
		"conditional_linux.go": "package example\ntype Conditional struct{}\nfunc (Conditional) ConditionalMethod() {}\n",
	}
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(root, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	dbPath := filepath.Join(t.TempDir(), "index.db")
	s, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := Index(s, root, nil); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite3", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, tc := range []struct {
		name string
		want bool
	}{{"LinuxMethod", true}, {"AmbiguousMethod", false}, {"ConditionalMethod", true}} {
		var parent sql.NullInt64
		if err := db.QueryRow(`SELECT parent_id FROM symbols WHERE name=?`, tc.name).Scan(&parent); err != nil {
			t.Fatal(err)
		}
		if parent.Valid != tc.want {
			t.Errorf("%s parent %v, want linked=%v", tc.name, parent, tc.want)
		}
	}
	if err := os.Remove(filepath.Join(root, "duplicate_windows.go")); err != nil {
		t.Fatal(err)
	}
	if _, err := Index(s, root, nil); err != nil {
		t.Fatal(err)
	}
	var parent sql.NullInt64
	if err := db.QueryRow(`SELECT parent_id FROM symbols WHERE name='AmbiguousMethod'`).Scan(&parent); err != nil {
		t.Fatal(err)
	}
	if !parent.Valid {
		t.Fatal("method remained unlinked after competing owner was removed")
	}
}

func TestGoReceiverOwnersRespectTestBuilds(t *testing.T) {
	root := t.TempDir()
	for name, src := range map[string]string{
		"method.go":     "package demo\nfunc (OnlyTest) OrdinaryMethod() {}\ntype Normal struct{}\nfunc (Normal) NormalMethod() {}\n",
		"owner_test.go": "package demo\ntype OnlyTest struct{}\nfunc (OnlyTest) TestMethod() {}\nfunc (Normal) TestNormalMethod() {}\n",
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(src), 0600); err != nil {
			t.Fatal(err)
		}
	}
	dbPath := filepath.Join(t.TempDir(), "index.db")
	s, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := Index(s, root, nil); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite3", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, tc := range []struct {
		name string
		want bool
	}{{"OrdinaryMethod", false}, {"TestMethod", true}, {"NormalMethod", true}, {"TestNormalMethod", true}} {
		var p sql.NullInt64
		if err := db.QueryRow(`SELECT parent_id FROM symbols WHERE name=?`, tc.name).Scan(&p); err != nil {
			t.Fatal(err)
		}
		if p.Valid != tc.want {
			t.Errorf("%s: parent %v, want linked %v", tc.name, p, tc.want)
		}
	}
}

func TestGoReceiverBuildConstraintImplication(t *testing.T) {
	root := t.TempDir()
	for name, src := range map[string]string{
		"owner_linux.go":    "package demo\ntype Cache struct{}\n",
		"method_linux.go":   "package demo\nfunc (Cache) SamePlatform() {}\n",
		"method_windows.go": "package demo\nfunc (Cache) OtherPlatform() {}\n",
		"owner_tag.go":      "//go:build enterprise || pro\n\npackage demo\ntype Feature struct{}\n",
		"method_tag.go":     "//go:build enterprise && secure\n\npackage demo\nfunc (Feature) Enterprise() {}\n",
		"owner_alt.go":      "//go:build !enterprise && !pro\n\npackage demo\ntype Feature struct{}\n",
		"method_all.go":     "package demo\nfunc (Feature) EveryBuild() {}\n",
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(src), 0600); err != nil {
			t.Fatal(err)
		}
	}
	dbPath := filepath.Join(t.TempDir(), "index.db")
	s, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := Index(s, root, nil); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite3", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, tc := range []struct{ name, parent string }{{"SamePlatform", "owner_linux.go"}, {"OtherPlatform", ""}, {"Enterprise", "owner_tag.go"}, {"EveryBuild", ""}} {
		var p sql.NullString
		err := db.QueryRow(`SELECT f.rel_path FROM symbols child LEFT JOIN symbols parent ON parent.id=child.parent_id LEFT JOIN files f ON f.id=parent.file_id WHERE child.name=?`, tc.name).Scan(&p)
		if err != nil {
			t.Fatal(err)
		}
		if p.String != tc.parent || p.Valid != (tc.parent != "") {
			t.Errorf("%s: parent %v, want %q", tc.name, p, tc.parent)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "owner_tag.go"), []byte("//go:build pro\n\npackage demo\ntype Feature struct{}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Index(s, root, nil); err != nil {
		t.Fatal(err)
	}
	var parent sql.NullInt64
	if err := db.QueryRow(`SELECT parent_id FROM symbols WHERE name='Enterprise'`).Scan(&parent); err != nil {
		t.Fatal(err)
	}
	if parent.Valid {
		t.Fatal("method retained stale owner after build constraint changed")
	}

}

func TestGoReceiverOwnersRespectCgoFiles(t *testing.T) {
	root := t.TempDir()
	for name, src := range map[string]string{
		"owner.go":    "package demo\nimport \"C\"\ntype CgoOnly struct{}\ntype BothCgo struct{}\n",
		"ordinary.go": "package demo\nfunc (CgoOnly) Ordinary() {}\n",
		"method.go":   "package demo\nimport \"C\"\nfunc (BothCgo) CgoMethod() {}\nfunc (Tagged) ImpliedTag() {}\n",
		"tagged.go":   "//go:build cgo\n\npackage demo\ntype Tagged struct{}\n",
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(src), 0600); err != nil {
			t.Fatal(err)
		}
	}
	dbPath := filepath.Join(t.TempDir(), "index.db")
	s, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := Index(s, root, nil); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite3", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, tc := range []struct {
		name string
		want bool
	}{{"Ordinary", false}, {"CgoMethod", true}, {"ImpliedTag", true}} {
		var parent sql.NullInt64
		if err := db.QueryRow(`SELECT parent_id FROM symbols WHERE name=?`, tc.name).Scan(&parent); err != nil {
			t.Fatal(err)
		}
		if parent.Valid != tc.want {
			t.Errorf("%s: linked=%v want=%v", tc.name, parent.Valid, tc.want)
		}
	}
}
