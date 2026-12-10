package embedded

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestRefreshIndexUpdatesRequestedProjectWithoutChangingHostCwd(t *testing.T) {
	root := newFixtureWorkspace(t, "BeforeRefresh")
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := RefreshIndex(context.Background(), root); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "sample.go"), []byte("package sample\nfunc AfterRefresh() {}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	progress, err := RefreshIndex(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	if progress.Parsed == 0 {
		t.Fatalf("changed source not refreshed: %+v", progress)
	}
	found := mustExec(t, root, "find", "AfterRefresh", "--json")
	if !strings.Contains(found, "AfterRefresh") {
		t.Fatalf("caller saw stale source: %s", found)
	}
	if old := mustExec(t, root, "find", "BeforeRefresh", "--json"); strings.Contains(old, "BeforeRefresh") {
		t.Fatalf("obsolete symbol retained: %s", old)
	}
	if after, err := os.Getwd(); err != nil || after != cwd {
		t.Fatalf("host cwd changed: %q, %v", after, err)
	}
}

func TestWatchProjectCancellationPreventsLateCallbacks(t *testing.T) {
	root := newFixtureWorkspace(t, "Watched")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var callbacks atomic.Int64
	err := WatchProject(ctx, root, time.Millisecond, func() { callbacks.Add(1) })
	if err != nil && !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "sample.go"), []byte("package sample\nfunc Updated() {}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if callbacks.Load() != 0 {
		t.Fatal("a canceled watcher delivered a callback")
	}
}
