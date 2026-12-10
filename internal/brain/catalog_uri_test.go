package brain

import (
	"bytes"
	"context"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/neur0map/prowl/internal/boundedio"
)

func TestDSNForPath(t *testing.T) {
	cases := []struct {
		name    string
		path    string
		windows bool
		uri     string
		decoded string
	}{
		{"windows drive slashes", "C:/Users/Nero/brain.db", true, "file:///C:/Users/Nero/brain.db", "/C:/Users/Nero/brain.db"},
		{"windows drive backslashes", `c:\Users\Nero\brain.db`, true, "file:///c:/Users/Nero/brain.db", "/c:/Users/Nero/brain.db"},
		{"windows escaped path", `C:\brain #?%\λ.db`, true, "file:///C:/brain%20%23%3F%25/%CE%BB.db", "/C:/brain #?%/λ.db"},
		{"windows special bytes", "C:\\brain\\a\t\xff.db", true, "file:///C:/brain/a%09%FF.db", "/C:/brain/a\t\xff.db"},
		{"windows UNC backslashes", `\\server\share name\brain #?%.db`, true, "file:////server/share%20name/brain%20%23%3F%25.db", "//server/share name/brain #?%.db"},
		{"windows UNC slashes", "//server/share/brain.db", true, "file:////server/share/brain.db", "//server/share/brain.db"},
		{"unix absolute", "/tmp/brain.db", false, "file:///tmp/brain.db", "/tmp/brain.db"},
		{"unix escaped path", "/tmp/brain #?%/λ.db", false, "file:///tmp/brain%20%23%3F%25/%CE%BB.db", "/tmp/brain #?%/λ.db"},
		{"unix literal escape", "/tmp/%2F/brain.db", false, "file:///tmp/%252F/brain.db", "/tmp/%2F/brain.db"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, mode := range []string{"ro", "rw", "rwc"} {
				t.Run(mode, func(t *testing.T) {
					dsn := dsnForPath(tc.path, mode, tc.windows)
					if got, _, _ := strings.Cut(dsn, "?"); got != tc.uri {
						t.Fatalf("URI = %q, want %q", got, tc.uri)
					}
					u, err := url.Parse(dsn)
					if err != nil {
						t.Fatal(err)
					}
					if u.Scheme != "file" || u.Host != "" || u.Opaque != "" || u.Fragment != "" || u.Path != tc.decoded {
						t.Fatalf("unexpected parsed URI: %#v", u)
					}
					want := url.Values{
						"mode":           {mode},
						"_busy_timeout":  {"100"},
						"_txlock":        {"immediate"},
						"_secure_delete": {"on"},
						"_foreign_keys":  {"on"},
					}
					if got := u.Query(); !reflect.DeepEqual(got, want) {
						t.Fatalf("SQLite flags = %v, want %v", got, want)
					}
				})
			}
		})
	}
}

func TestCatalogOpenSpecialPath(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("exercises Linux filenames including literal backslashes")
	}
	home := filepath.Join(t.TempDir(), "brain #?% &+λ\\literal")
	ctx := context.Background()
	c, err := Open(ctx, Options{Home: home, Create: true})
	if err != nil {
		t.Fatal(err)
	}
	key := append([]byte(nil), c.key...)
	if err = c.Close(); err != nil {
		t.Fatal(err)
	}
	c, err = Open(ctx, Options{Home: home})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if !bytes.Equal(c.key, key) {
		t.Fatal("reopening the special path did not retain the private memory key")
	}
	var sequence int
	var name, path string
	if err = c.db.QueryRowContext(ctx, "PRAGMA database_list").Scan(&sequence, &name, &path); err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(home, "brain.db"); path != want {
		t.Fatalf("SQLite opened %q, want %q", path, want)
	}
	for _, item := range []struct {
		path string
		mode os.FileMode
	}{{home, 0700}, {filepath.Join(home, "brain.db"), 0600}} {
		info, err := os.Stat(item.path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != item.mode {
			t.Fatalf("permissions for %q = %o, want %o", item.path, info.Mode().Perm(), item.mode)
		}
	}
}

func TestPrivateDirPreservesAncestors(t *testing.T) {
	parent := t.TempDir()
	if err := os.Chmod(parent, 0751); err != nil {
		t.Fatal(err)
	}
	existing := filepath.Join(parent, "existing")
	if err := os.Mkdir(existing, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(existing, 0755); err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(existing, "new", "brain")
	if err := privateDir(home); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		for _, item := range []struct {
			path string
			mode os.FileMode
		}{{parent, 0751}, {existing, 0755}, {filepath.Dir(home), 0700}, {home, 0700}} {
			info, err := os.Stat(item.path)
			if err != nil {
				t.Fatal(err)
			}
			if info.Mode().Perm() != item.mode {
				t.Fatalf("permissions for %q = %o, want %o", item.path, info.Mode().Perm(), item.mode)
			}
		}
	}
	if err := privateDir(existing); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(existing)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0700 {
			t.Fatalf("existing final directory permissions = %o, want 700", info.Mode().Perm())
		}
	}
}

func TestPrivateDirRejectsCollisions(t *testing.T) {
	for _, kind := range []string{"file", "symlink"} {
		for _, position := range []string{"ancestor", "final"} {
			t.Run(kind+"/"+position, func(t *testing.T) {
				parent := t.TempDir()
				collision := filepath.Join(parent, "collision")
				outside := t.TempDir()
				if err := os.Chmod(outside, 0751); err != nil {
					t.Fatal(err)
				}
				if kind == "file" {
					if err := os.WriteFile(collision, []byte("untouched"), 0600); err != nil {
						t.Fatal(err)
					}
				} else if err := os.Symlink(outside, collision); err != nil {
					if runtime.GOOS == "windows" {
						t.Skipf("symlink creation unavailable: %v", err)
					}
					t.Fatal(err)
				}
				home := collision
				if position == "ancestor" {
					home = filepath.Join(collision, "brain")
				}
				if err := privateDir(home); !errors.Is(err, boundedio.ErrNonRegular) {
					t.Fatalf("privateDir(%q) = %v, want nonregular collision", home, err)
				}
				if kind == "file" {
					data, err := os.ReadFile(collision)
					if err != nil || string(data) != "untouched" {
						t.Fatalf("collision file changed: %q, %v", data, err)
					}
				} else {
					target, err := os.Readlink(collision)
					if err != nil || target != outside {
						t.Fatalf("collision symlink changed: %q, %v", target, err)
					}
				}
				entries, err := os.ReadDir(outside)
				if err != nil {
					t.Fatal(err)
				}
				if len(entries) != 0 {
					t.Fatal("privateDir wrote through the collision")
				}
				if runtime.GOOS != "windows" {
					info, err := os.Stat(outside)
					if err != nil {
						t.Fatal(err)
					}
					if info.Mode().Perm() != 0751 {
						t.Fatalf("outside permissions changed to %o", info.Mode().Perm())
					}
				}
			})
		}
	}
}

func TestPrivateDirRejectsRelativePath(t *testing.T) {
	if err := privateDir("relative/brain"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("privateDir(relative) = %v, want invalid", err)
	}
}

func TestCatalogRejectsRootHome(t *testing.T) {
	root := filepath.VolumeName(t.TempDir()) + string(filepath.Separator)
	c, err := Open(context.Background(), Options{Home: root, Create: true})
	if c != nil {
		c.Close()
		t.Fatal("opened the volume root as a private brain home")
	}
	if !errors.Is(err, ErrInvalid) {
		t.Fatalf("Open(volume root) = %v, want invalid", err)
	}
}
