package workspace

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/neur0map/prowl/internal/boundedio"
)

func TestObjectIdentitySurvivesRenameButNotReplacement(t *testing.T) {
	for _, kind := range []string{"file", "directory"} {
		t.Run(kind, func(t *testing.T) {
			home := isolateBrain(t)
			base := t.TempDir()
			original := filepath.Join(base, "original")
			create := func(path string) {
				t.Helper()
				if kind == "directory" {
					if err := os.Mkdir(path, 0o700); err != nil {
						t.Fatal(err)
					}
				} else if err := os.WriteFile(path, []byte("identical payload\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			identity := func(path string) string {
				t.Helper()
				id, err := ObjectIdentity(path)
				if err != nil {
					t.Fatal(err)
				}
				return id
			}
			create(original)
			before := identity(original)
			moved := filepath.Join(base, "moved")
			if err := os.Rename(original, moved); err != nil {
				t.Fatal(err)
			}
			if got := identity(moved); got != before {
				t.Fatalf("rename changed object identity: %q != %q", got, before)
			}
			// Keep the original object live at moved so inode/file-index reuse
			// cannot make this replacement fixture ambiguous.
			create(original)
			if got := identity(original); got == before {
				t.Fatalf("replacement reused the previous %s identity", kind)
			}
			if got := identity(moved); got != before {
				t.Fatal("replacement at the old name changed the moved object's identity")
			}
			if kind == "file" {
				data, err := os.ReadFile(moved)
				if err != nil || string(data) != "identical payload\n" {
					t.Fatalf("identity lookup changed file bytes: %q %v", data, err)
				}
			}
			if _, err := os.Stat(home); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("identity lookup initialized managed state: %v", err)
			}
		})
	}
}

func TestObjectIdentityRejectsSymlinks(t *testing.T) {
	isolateBrain(t)
	base := t.TempDir()
	file := filepath.Join(base, "file")
	if err := os.WriteFile(file, []byte("keep\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(base, "directory")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{file, dir} {
		link := target + "-link"
		if err := os.Symlink(target, link); err != nil {
			if runtime.GOOS == "windows" {
				t.Skipf("symbolic links unavailable: %v", err)
			}
			t.Fatal(err)
		}
		if _, err := ObjectIdentity(link); !errors.Is(err, boundedio.ErrSymlink) {
			t.Fatalf("symlink target accepted: %v", err)
		}
		if target == dir {
			if _, err := ObjectIdentity(link + string(filepath.Separator)); !errors.Is(err, boundedio.ErrSymlink) {
				t.Fatalf("trailing separator bypassed symlink refusal: %v", err)
			}
		}
	}
}

func TestObjectIdentityRejectsFIFOWithoutBlocking(t *testing.T) {
	isolateBrain(t)
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no POSIX FIFO contract")
	}
	if _, err := exec.LookPath("mkfifo"); err != nil {
		t.Skip("mkfifo unavailable")
	}
	path := filepath.Join(t.TempDir(), "pipe")
	if err := exec.Command("mkfifo", path).Run(); err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() {
		_, err := ObjectIdentity(path)
		result <- err
	}()
	select {
	case err := <-result:
		if !errors.Is(err, boundedio.ErrNonRegular) {
			t.Fatalf("FIFO target accepted: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("object identity blocked opening a FIFO")
	}
}

func TestObjectIdentityRequiresExistingObject(t *testing.T) {
	isolateBrain(t)
	if _, err := ObjectIdentity(filepath.Join(t.TempDir(), "missing")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing object accepted: %v", err)
	}
	if _, err := ObjectIdentity(""); !errors.Is(err, os.ErrInvalid) {
		t.Fatalf("empty path accepted as current directory: %v", err)
	}
}
