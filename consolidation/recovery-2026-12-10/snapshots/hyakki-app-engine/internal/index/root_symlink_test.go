package index

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neur0map/prowl/internal/store"
)

func TestSourceSnapshotIncludesFilesThroughSymlinkRoot(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "real")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "source.ts"), []byte("export const Orchid = 1;\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "project")
	if err := os.Symlink(root, link); err != nil {
		t.Skip(err)
	}
	snapshot, err := SourceSnapshotWithOptionsContext(context.Background(), link, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Paths) != 1 || snapshot.Paths[0] != "source.ts" {
		t.Fatalf("snapshot omitted symlink project sources: %+v", snapshot.Paths)
	}
}

func TestSourceSnapshotRejectsRetargetedSymlinkRoot(t *testing.T) {
	dir := t.TempDir()
	original := filepath.Join(dir, "original")
	replacement := filepath.Join(dir, "replacement")
	for _, path := range []string{original, replacement} {
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(path, "source.ts"), []byte("export const Orchid = 1;\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(dir, "project")
	if err := os.Symlink(original, link); err != nil {
		t.Skip(err)
	}
	_, err := sourceSnapshotWithOptionsInspectContext(context.Background(), link, Options{}, 0, func(ctx context.Context, candidate sourceCandidate, rel string, entry fs.DirEntry) (string, error) {
		if err := os.Remove(link); err != nil {
			return "", err
		}
		if err := os.Symlink(replacement, link); err != nil {
			return "", err
		}
		return snapshotCandidateEntry(ctx, candidate, rel, entry)
	})
	if !errors.Is(err, ErrSourcesChanged) {
		t.Fatalf("retargeted root error = %v", err)
	}
}

func TestIndexIncludesFilesThroughSymlinkRoot(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "real")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "source.go"), []byte("package fixture\nfunc Orchid() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "project")
	if err := os.Symlink(root, link); err != nil {
		t.Skip(err)
	}
	db := openStore(t)
	result, err := IndexWithOptions(db, link, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if result.Indexed != 1 {
		t.Fatalf("indexed %d sources, want 1", result.Indexed)
	}
}

func TestIndexRejectsRootRetargetedAfterDiscovery(t *testing.T) {
	dir := t.TempDir()
	original, replacement := filepath.Join(dir, "original"), filepath.Join(dir, "replacement")
	for _, entry := range []struct{ path, symbol string }{{original, "Orchid"}, {replacement, "Secret"}} {
		if err := os.Mkdir(entry.path, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(entry.path, "source.go"), []byte("package fixture\nfunc "+entry.symbol+"() {}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(dir, "project")
	if err := os.Symlink(original, link); err != nil {
		t.Skip(err)
	}
	db := openStore(t)
	_, err := indexWithOptions(context.Background(), db, link, Options{}, func(progress Progress) error {
		if progress.Phase == "indexing" && progress.Percent == 1 {
			if err := os.Remove(link); err != nil {
				return err
			}
			return os.Symlink(replacement, link)
		}
		return nil
	})
	if !errors.Is(err, ErrSourcesChanged) {
		t.Fatalf("retargeted root error = %v", err)
	}
	if hits, err := db.SymbolsByName("Secret", 5); err != nil || len(hits) != 0 {
		t.Fatalf("indexed replacement contents: %v, %v", hits, err)
	}
	if state, err := db.GetMeta("index_state"); err != nil || state != "incomplete" {
		t.Fatalf("index state = %q, %v", state, err)
	}
}

func TestIndexBuildContextUsesPinnedRootAfterRetarget(t *testing.T) {
	dir := t.TempDir()
	original, replacement := filepath.Join(dir, "original"), filepath.Join(dir, "replacement")
	for _, entry := range []struct{ path, module string }{{original, "example.com/original"}, {replacement, "example.com/replacement"}} {
		if err := os.Mkdir(entry.path, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(entry.path, "go.mod"), []byte("module fixture\nrequire "+entry.module+" v1.0.0\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(dir, "project")
	if err := os.Symlink(original, link); err != nil {
		t.Skip(err)
	}
	db := openStore(t)
	_, err := indexWithOptions(context.Background(), db, link, Options{}, func(progress Progress) error {
		if progress.Phase == "indexing" && progress.Percent == 1 {
			if err := os.Remove(link); err != nil {
				return err
			}
			return os.Symlink(replacement, link)
		}
		return nil
	})
	if !errors.Is(err, ErrSourcesChanged) {
		t.Fatalf("retargeted root error = %v", err)
	}
	value, err := db.GetMeta("go_build_context")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(value, "example.com/replacement") || !strings.Contains(value, "example.com/original") {
		t.Fatalf("build context read wrong root: %s", value)
	}
}

func TestIndexPackageMetadataUsesPinnedRootAfterRetarget(t *testing.T) {
	dir := t.TempDir()
	original, replacement := filepath.Join(dir, "original"), filepath.Join(dir, "replacement")
	for _, entry := range []struct{ path, name string }{{original, "original-package"}, {replacement, "replacement-package"}} {
		if err := os.Mkdir(entry.path, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(entry.path, "package.json"), []byte(`{"name":"`+entry.name+`"}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(dir, "project")
	if err := os.Symlink(original, link); err != nil {
		t.Skip(err)
	}
	db := openStore(t)
	_, err := indexWithOptions(context.Background(), db, link, Options{}, func(progress Progress) error {
		if progress.Phase == "indexing" && progress.Percent == 1 {
			if err := os.Remove(link); err != nil {
				return err
			}
			return os.Symlink(replacement, link)
		}
		return nil
	})
	if !errors.Is(err, ErrSourcesChanged) {
		t.Fatalf("retargeted root error = %v", err)
	}
	value, err := db.GetMeta("ts_packages")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(value, "replacement-package") || !strings.Contains(value, "original-package") {
		t.Fatalf("package metadata read wrong root: %s", value)
	}
}

func TestLanguageMetadataReadsPinnedRoot(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "project")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(dir, name, value string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(value), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(root, "Cargo.toml", "[package]\nname = \"original-rust\"\n")
	write(root, "package.json", `{"name":"original-ts"}`)
	write(root, "pubspec.yaml", "name: original_dart\n")
	write(root, "tsconfig.json", `{"extends":"./base.json"}`)
	write(root, "base.json", `{"compilerOptions":{"paths":{"@original/*":["src/*"]}}}`)
	pinned, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer pinned.Close()
	if err := os.Rename(root, filepath.Join(base, "old")); err != nil {
		t.Skip(err)
	}
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	write(root, "Cargo.toml", "[package]\nname = \"wrong\"\n")
	write(root, "package.json", `{"name":"wrong"}`)
	write(root, "pubspec.yaml", "name: wrong\n")
	write(root, "tsconfig.json", `{"compilerOptions":{"paths":{"@wrong/*":["src/*"]}}}`)
	files := []store.File{{RelPath: "Cargo.toml"}, {RelPath: "package.json"}, {RelPath: "pubspec.yaml"}, {RelPath: "tsconfig.json"}}
	for _, check := range []struct{ got, want string }{
		{rustCrates(pinned, files), "original_rust"}, {tsPackages(pinned, files), "original-ts"}, {dartPackages(pinned, files), "original_dart"}, {tsAliases(pinned, files), "@original/"},
	} {
		if !strings.Contains(check.got, check.want) {
			t.Fatalf("metadata %q lacks %q", check.got, check.want)
		}
	}
}

func TestPinnedManifestPreservesLargePackageMetadata(t *testing.T) {
	root := t.TempDir()
	content := `{"name":"large-package","padding":"` + strings.Repeat("x", 4<<20) + `"}`
	if err := os.WriteFile(filepath.Join(root, "package.json"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	pinned, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer pinned.Close()
	if got := tsPackages(pinned, []store.File{{RelPath: "package.json"}}); !strings.Contains(got, "large-package") {
		t.Fatalf("missing metadata for large valid manifest: %q", got)
	}
}
