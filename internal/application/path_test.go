package application

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestResolvePathHonorsUnattachedRootWithoutFilesystemChanges(t *testing.T) {
	cwd := t.TempDir()
	t.Chdir(cwd)
	parent := t.TempDir()
	root := filepath.Join(parent, "unattached")
	t.Setenv("PROWL_BRAIN_HOME", filepath.Join(t.TempDir(), "brain"))
	ctx := WithRoot(context.Background(), root)
	for _, item := range []struct{ path, want string }{
		{"", root},
		{".", root},
		{"nested/source.go", filepath.Join(root, "nested", "source.go")},
		{"notes/../exports/new-notebook", filepath.Join(root, "exports", "new-notebook")},
		{"../destination/new-note.md", filepath.Join(parent, "destination", "new-note.md")},
	} {
		got, err := ResolvePath(ctx, item.path)
		if err != nil || got != item.want {
			t.Fatalf("ResolvePath(%q) = %q, %v; want %q", item.path, got, err, item.want)
		}
	}
	if entries, err := os.ReadDir(parent); err != nil || len(entries) != 0 {
		t.Fatalf("resolving paths created source/destination state: %v, %v", entries, err)
	}
	if got, err := os.Getwd(); err != nil || got != cwd {
		t.Fatalf("ResolvePath changed process cwd: %q, %v", got, err)
	}
}

func TestResolvePathPreservesAbsoluteInputAndUsesCwdFallback(t *testing.T) {
	cwd := t.TempDir()
	t.Chdir(cwd)
	root := t.TempDir()
	absolute := root + string(filepath.Separator) + "nested" + string(filepath.Separator) + ".." + string(filepath.Separator) + "destination.md"
	got, err := ResolvePath(WithRoot(context.Background(), filepath.Join(cwd, "unrelated")), absolute)
	if err != nil || got != filepath.Clean(absolute) {
		t.Fatalf("absolute path was rebound: %q, %v", got, err)
	}
	for _, ctx := range []context.Context{context.Background(), WithRoot(context.Background(), "")} {
		got, err := ResolvePath(ctx, "nested/destination.md")
		if err != nil || got != filepath.Join(cwd, "nested", "destination.md") {
			t.Fatalf("cwd fallback = %q, %v", got, err)
		}
	}
	got, err = ResolvePath(WithRoot(context.Background(), "relative-root"), "nested/destination.md")
	if err != nil || got != filepath.Join(cwd, "relative-root", "nested", "destination.md") {
		t.Fatalf("relative context root = %q, %v", got, err)
	}
}

func TestResolvePathHonorsCancellation(t *testing.T) {
	canceled, cancel := context.WithCancel(WithRoot(context.Background(), "unused-root"))
	cancel()
	expired, stop := context.WithDeadline(context.Background(), time.Unix(0, 0))
	defer stop()
	for _, item := range []struct {
		ctx  context.Context
		want error
	}{
		{canceled, context.Canceled},
		{expired, context.DeadlineExceeded},
	} {
		for _, path := range []string{"relative/destination", filepath.Join(t.TempDir(), "absolute-destination")} {
			got, err := ResolvePath(item.ctx, path)
			if got != "" || !errors.Is(err, item.want) {
				t.Fatalf("canceled ResolvePath = %q, %v; want %v", got, err, item.want)
			}
		}
	}
}

func TestResolvePathUsesExistingMarkerlessRoot(t *testing.T) {
	t.Chdir(t.TempDir())
	root := t.TempDir()
	got, err := ResolvePath(WithRoot(context.Background(), root), "nested/destination")
	if err != nil || got != filepath.Join(root, "nested", "destination") {
		t.Fatalf("markerless context root = %q, %v", got, err)
	}
	if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
		t.Fatalf("markerless resolution created workspace state: %v, %v", entries, err)
	}
}
