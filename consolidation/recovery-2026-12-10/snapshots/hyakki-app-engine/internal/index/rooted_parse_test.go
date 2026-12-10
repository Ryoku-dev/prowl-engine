package index

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParseFileDoesNotFollowReplacementOutsideRoot(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	secret := filepath.Join(outside, "secret.ts")
	if err := os.WriteFile(secret, []byte("export const OutsideOrchid = 1;\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(root, "source.ts")); err != nil {
		t.Skipf("cannot create a symbolic link: %v", err)
	}
	dir, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	result := parseFile(dir, "source.ts", Options{}, true, nil)
	if result.err == nil || result.detected {
		t.Fatalf("parse followed replacement outside the project: %+v", result)
	}
}

func TestParseFileUsesPinnedRootWhenProjectPathIsReplaced(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "project")
	outside := filepath.Join(base, "outside")
	for _, dir := range []string{root, outside} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "source.ts"), []byte("export const PublicLantern = 1;\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "source.ts"), []byte("export const OutsideOrchid = 1;\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	if err := os.Rename(root, filepath.Join(base, "original")); err != nil {
		t.Skipf("cannot replace an open directory: %v", err)
	}
	if err := os.Symlink(outside, root); err != nil {
		t.Skipf("cannot create a symbolic link: %v", err)
	}
	result := parseFile(dir, "source.ts", Options{}, true, nil)
	if result.err != nil || len(result.res.Symbols) != 1 || result.res.Symbols[0].Name != "PublicLantern" {
		t.Fatalf("parse did not use the pinned project: %+v", result)
	}
}
