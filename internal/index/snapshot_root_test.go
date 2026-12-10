package index

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestUnboundedSnapshotPinsRootAcrossReplacement(t *testing.T) {
	parent := t.TempDir()
	root, outside := filepath.Join(parent, "project"), filepath.Join(parent, "outside")
	for _, dir := range []string{root, outside} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "source.go"), []byte("package original\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "source.go"), []byte("package outside\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	changed := false
	inspect := func(ctx context.Context, candidate sourceCandidate, rel string, entry os.DirEntry) (string, error) {
		if !changed {
			changed = true
			if err := os.Rename(root, filepath.Join(parent, "original")); err != nil {
				return "", err
			}
			if err := os.Symlink(outside, root); err != nil {
				return "", err
			}
		}
		return snapshotCandidateEntry(ctx, candidate, rel, entry)
	}
	_, err := sourceSnapshotWithOptionsInspectContext(context.Background(), root, Options{}, 0, inspect)
	if !errors.Is(err, ErrSourcesChanged) {
		t.Fatalf("snapshot accepted a replaced project root: %v", err)
	}
}

func TestUnboundedSnapshotPinsSourceAcrossReplacement(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	source := filepath.Join(root, "source.go")
	if err := os.WriteFile(source, []byte("package original\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(outside, "secret.go")
	if err := os.WriteFile(secret, []byte("package outside\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	baseline, err := SourceSnapshotWithOptionsContext(context.Background(), root, Options{})
	if err != nil {
		t.Fatal(err)
	}
	inspect := func(ctx context.Context, candidate sourceCandidate, rel string, entry os.DirEntry) (string, error) {
		if err := os.Rename(source, filepath.Join(root, "moved.go")); err != nil {
			return "", err
		}
		if err := os.Symlink(secret, source); err != nil {
			return "", err
		}
		return snapshotCandidateEntry(ctx, candidate, rel, entry)
	}
	got, err := sourceSnapshotWithOptionsInspectContext(context.Background(), root, Options{}, 0, inspect)
	if err != nil {
		t.Fatal(err)
	}
	if got.Signature != baseline.Signature {
		t.Fatalf("snapshot followed a replacement source: got %v, original %v", got.Signature, baseline.Signature)
	}
}
