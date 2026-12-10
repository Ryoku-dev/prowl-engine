//go:build windows

package workspace

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/neur0map/prowl/internal/boundedio"
	"github.com/neur0map/prowl/internal/store"
	"golang.org/x/sys/windows"
)

func TestLegacyPreflightWindowsPathAliases(t *testing.T) {
	base, err := canonicalDirectory(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	parent := filepath.Join(base, "Legacy Source With Long Directory Names", Dir)
	if err := os.MkdirAll(parent, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"case", "short"} {
		t.Run(kind, func(t *testing.T) {
			alias := strings.ToLower(parent)
			if kind == "short" {
				name, err := windows.UTF16PtrFromString(parent)
				if err != nil {
					t.Fatal(err)
				}
				buffer := make([]uint16, len(parent)+windows.MAX_PATH)
				n, err := windows.GetShortPathName(name, &buffer[0], uint32(len(buffer)))
				if err != nil {
					t.Fatal(err)
				}
				if n >= uint32(len(buffer)) {
					buffer = make([]uint16, n+1)
					if _, err := windows.GetShortPathName(name, &buffer[0], uint32(len(buffer))); err != nil {
						t.Fatal(err)
					}
				}
				alias = windows.UTF16ToString(buffer)
				if strings.EqualFold(alias, parent) {
					t.Skip("test volume does not provide an 8.3 alias")
				}
			}
			original, err := os.Stat(parent)
			if err != nil {
				t.Fatal(err)
			}
			aliased, err := os.Stat(alias)
			if err != nil || !os.SameFile(original, aliased) {
				t.Fatalf("alias does not address fixture directory: %v", err)
			}
			path := filepath.Join(alias, kind+".db")
			if info, err := preflightLegacySource(context.Background(), path); err != nil || info != nil {
				t.Fatalf("missing source through %s alias: info=%v err=%v", kind, info, err)
			}
			canonical := filepath.Join(parent, kind+".db")
			db, err := sql.Open("sqlite3", sqliteDSN(canonical, "rwc"))
			if err != nil {
				t.Fatal(err)
			}
			_, schemaErr := db.Exec(`CREATE TABLE meta(key TEXT PRIMARY KEY,value TEXT); INSERT INTO meta VALUES('schema_version',?)`, strconv.Itoa(store.SchemaVersion+1))
			closeErr := db.Close()
			if schemaErr != nil || closeErr != nil {
				t.Fatalf("create future source: %v %v", schemaErr, closeErr)
			}
			before := sourceBytes(t, parent)
			if _, err := preflightLegacySource(context.Background(), path); err == nil || !strings.Contains(err.Error(), "newer than supported") {
				t.Fatalf("future source through %s alias not inspected: %v", kind, err)
			}
			if !reflect.DeepEqual(before, sourceBytes(t, parent)) {
				t.Fatal("alias preflight modified future source bytes")
			}
		})
	}
}

func TestLegacyFileInfoWindowsLongPath(t *testing.T) {
	parent, err := canonicalDirectory(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for len(parent) < 320 {
		parent = filepath.Join(parent, "long-directory-component")
	}
	if err := os.MkdirAll(parent, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(parent, "index.db")
	if info, err := preflightLegacySource(context.Background(), path); err != nil || info != nil {
		t.Fatalf("missing long-path source: info=%v err=%v", info, err)
	}
	if err := os.WriteFile(path, []byte("long-path source bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	original, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	info, err := legacyFileInfo(path)
	if err != nil || info == nil || !os.SameFile(original, info) {
		t.Fatalf("long-path source identity lost: info=%v err=%v", info, err)
	}
}

func TestLegacyPreflightWindowsRefusesJunctionAncestor(t *testing.T) {
	base, err := canonicalDirectory(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(base, "source")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(base, "junction")
	if output, err := exec.Command("cmd", "/c", "mklink", "/J", alias, target).CombinedOutput(); err != nil {
		t.Skipf("directory junctions unavailable: %v: %s", err, output)
	}
	if err := os.WriteFile(filepath.Join(target, "index.db"), []byte("untouched source"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"index.db", "missing.db"} {
		if _, err := preflightLegacySource(context.Background(), filepath.Join(alias, name)); !errors.Is(err, boundedio.ErrSymlink) {
			t.Fatalf("junction ancestor for %s not refused: %v", name, err)
		}
	}
}
