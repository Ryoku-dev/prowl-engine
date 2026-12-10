package workspace

import (
	"context"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestCatalogSQLiteDSNPlatformPaths(t *testing.T) {
	cases := []struct {
		name    string
		path    string
		windows bool
		want    string
	}{
		{"upper drive backslashes", `C:\Users\Nero\brain.db`, true, "/C:/Users/Nero/brain.db"},
		{"lower drive backslashes", `c:\Users\Nero\brain.db`, true, "/c:/Users/Nero/brain.db"},
		{"upper drive slashes", "C:/Users/Nero/brain.db", true, "/C:/Users/Nero/brain.db"},
		{"lower drive slashes", "c:/Users/Nero/brain.db", true, "/c:/Users/Nero/brain.db"},
		{"drive special bytes", `C:\brain space #?%雪\brain.db`, true, "/C:/brain space #?%雪/brain.db"},
		{"UNC backslashes", `\\server\share\brain space #?%雪\brain.db`, true, "//server/share/brain space #?%雪/brain.db"},
		{"UNC slashes", "//server/share/brain space #?%雪/brain.db", true, "//server/share/brain space #?%雪/brain.db"},
		{"Unix absolute", "/home/nero/brain space #?%雪/brain.db", false, "/home/nero/brain space #?%雪/brain.db"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, mode := range []string{"rwc", "rw", "ro"} {
				t.Run(mode, func(t *testing.T) {
					dsn := sqliteDSNForPath(tc.path, mode, tc.windows)
					for _, immutable := range []bool{false, true} {
						candidate := dsn
						if immutable {
							candidate += "&immutable=1"
						}
						u, err := url.Parse(candidate)
						if err != nil {
							t.Fatalf("parse %q: %v", candidate, err)
						}
						if u.Scheme != "file" || u.Host != "" || u.Opaque != "" || u.Path != tc.want || u.Fragment != "" {
							t.Fatalf("URI = %#v, want file URI with empty host and path %q", u, tc.want)
						}
						if strings.ContainsAny(candidate, " #雪") {
							t.Fatalf("unescaped path bytes in %q", candidate)
						}
						q, err := url.ParseQuery(u.RawQuery)
						if err != nil {
							t.Fatal(err)
						}
						want := url.Values{"mode": {mode}, "_busy_timeout": {"100"}, "_foreign_keys": {"on"}}
						if immutable {
							want.Set("immutable", "1")
						}
						if q.Encode() != want.Encode() {
							t.Fatalf("query = %v, want %v", q, want)
						}
					}
				})
			}
		})
	}
}

func TestCatalogSpecialPathKeepsPrivatePermissions(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("checks Linux special filename bytes and private permission bits")
	}
	home := filepath.Join(filepath.Dir(isolateBrain(t)), "brain space #?%雪")
	t.Setenv("PROWL_BRAIN_HOME", home)
	ctx := context.Background()
	db, gotHome, closeCatalog, err := openCatalog(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	defer closeCatalog()
	if gotHome != home {
		t.Fatalf("catalog home = %q, want %q", gotHome, home)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO brain_workspace_meta(key,value) VALUES('uri_test','persisted')`); err != nil {
		t.Fatal(err)
	}
	closeCatalog()

	readOnly, _, closeReadOnly, err := openCatalog(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	defer closeReadOnly()
	var value string
	if err := readOnly.QueryRowContext(ctx, `SELECT value FROM brain_workspace_meta WHERE key='uri_test'`).Scan(&value); err != nil {
		t.Fatal(err)
	}
	if value != "persisted" {
		t.Fatalf("reopened catalog value = %q", value)
	}
	for _, item := range []struct {
		path string
		perm os.FileMode
	}{
		{home, 0o700},
		{filepath.Join(home, "brain.db"), 0o600},
	} {
		info, err := os.Stat(item.path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != item.perm {
			t.Fatalf("permissions for %q = %o, want %o", item.path, info.Mode().Perm(), item.perm)
		}
	}
}
