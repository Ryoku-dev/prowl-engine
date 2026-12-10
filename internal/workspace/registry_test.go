package workspace

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func indexedRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	ws, err := Create(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ws.DB, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestRegisterConcurrentDoesNotLose(t *testing.T) {
	isolateBrain(t)
	const n = 16
	roots := make([]string, n)
	for i := range roots {
		roots[i] = indexedRoot(t)
	}
	start := make(chan struct{})
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := range roots {
		wg.Add(1)
		go func(i int) { defer wg.Done(); <-start; errs[i] = Register(roots[i], true) }(i)
	}
	close(start)
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("register %d: %v", i, err)
		}
	}
	list, err := List()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != n {
		t.Fatalf("registry has %d entries, want %d", len(list), n)
	}
	seen := make(map[string]bool, len(list))
	for _, e := range list {
		seen[e.Root] = true
	}
	for _, root := range roots {
		if !seen[root] {
			t.Fatalf("registration lost %s", root)
		}
	}
}

func TestCatalogUsesPrivateModesWithoutCreatingOldRegistry(t *testing.T) {
	isolateBrain(t)
	if err := Register(indexedRoot(t), true); err != nil {
		t.Fatal(err)
	}
	home, _ := BrainHome()
	for _, name := range []string{"brain.db", "catalog.lock"} {
		info, err := os.Stat(filepath.Join(home, name))
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("%s permissions = %o", name, info.Mode().Perm())
		}
	}
	path, _ := registryPath()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("old JSON registry created: %v", err)
	}
}
