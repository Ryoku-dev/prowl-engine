package query

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func gitRepo(t *testing.T, root string) func(args ...string) {
	t.Helper()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "--quiet")
	return git
}

func TestHistoryReturnsCommitsTouchingTheSymbol(t *testing.T) {
	root := t.TempDir()
	git := gitRepo(t, root)
	write := func(body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, "a.go"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("package p\n\nfunc Target() int {\n\treturn 1\n}\n")
	git("add", "-A")
	git("commit", "--quiet", "-m", "feat: add Target")
	write("package p\n\nfunc Target() int {\n\treturn 2\n}\n")
	git("add", "-A")
	git("commit", "--quiet", "-m", "fix: correct Target")
	q := indexedAt(t, root)
	result, err := q.History(context.Background(), root, "Target", 10)
	if err != nil {
		t.Fatal(err)
	}
	if result.Complete || result.Reason != "line_walk_scope" || result.Revision == "" {
		t.Fatalf("missing scope disclosure: %+v", result)
	}
	commits := result.Commits
	if len(commits) != 2 {
		t.Fatalf("got %d commits, want 2", len(commits))
	}
	if commits[0].Subject != "fix: correct Target" {
		t.Fatalf("newest = %q", commits[0].Subject)
	}
	if commits[0].Author == "" || commits[0].Date == "" || len(commits[0].Commit) != 40 {
		t.Fatalf("incomplete commit metadata: %+v", commits[0])
	}
	if commits[0].File != "a.go" {
		t.Fatalf("commit file = %q", commits[0].File)
	}
}

func TestHistoryWithoutGitReturnsExplicitMissingSymbol(t *testing.T) {
	q := indexed(t)
	root := filepath.Join("..", "..", "testdata", "sample-config")
	result, err := q.History(context.Background(), root, "no-such-symbol-anywhere", 10)
	if err != nil {
		t.Fatal(err)
	}
	if !result.Complete || result.Reason != "symbol_not_found" || len(result.Commits) != 0 {
		t.Fatalf("missing symbol = %+v", result)
	}
}

func TestHistoryOutsideGitRepoIsUnavailable(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.go"), []byte("package p\n\nfunc Target() int { return 1 }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	q := indexedAt(t, root)
	result, err := q.History(context.Background(), root, "Target", 10)
	if err != nil {
		t.Fatal(err)
	}
	if result.Complete || result.Reason != "unavailable" || len(result.Commits) != 0 {
		t.Fatalf("non-repository = %+v", result)
	}
}

func TestHistoryUntrackedFileIsExplicit(t *testing.T) {
	root := t.TempDir()
	git := gitRepo(t, root)
	if err := os.WriteFile(filepath.Join(root, "tracked.go"), []byte("package p\n\nfunc Anchor() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git("add", "-A")
	git("commit", "--quiet", "-m", "init")
	if err := os.WriteFile(filepath.Join(root, "loose.go"), []byte("package p\n\nfunc Target() int { return 1 }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	q := indexedAt(t, root)
	result, err := q.History(context.Background(), root, "Target", 10)
	if err != nil {
		t.Fatal(err)
	}
	if result.Complete || result.Reason != "untracked_or_absent" || len(result.Commits) != 0 {
		t.Fatalf("untracked = %+v", result)
	}
}

func TestHistoryHonorsLimit(t *testing.T) {
	root := t.TempDir()
	git := gitRepo(t, root)
	for i := 1; i <= 5; i++ {
		body := fmt.Sprintf("package p\n\nfunc Target() int {\n\treturn %d\n}\n", i)
		if err := os.WriteFile(filepath.Join(root, "a.go"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		git("add", "-A")
		git("commit", "--quiet", "-m", fmt.Sprintf("change %d", i))
	}
	q := indexedAt(t, root)
	result, err := q.History(context.Background(), root, "Target", 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Commits) != 2 || result.Complete || result.Reason != "limit" {
		t.Fatalf("limit 2 = %+v", result)
	}
}

func TestHistoryUsesPinnedSymbolInsteadOfWorktreeLines(t *testing.T) {
	root := t.TempDir()
	git := gitRepo(t, root)
	if err := os.WriteFile(filepath.Join(root, "a.go"), []byte("package p\nfunc Target() int { return 7 }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git("add", "-A")
	git("commit", "--quiet", "-m", "target exists")
	if err := os.WriteFile(filepath.Join(root, "a.go"), []byte("package p\n\n\n\n\n\nfunc Target() int { return 8 }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	q := indexedAt(t, root)
	result, err := q.History(context.Background(), root, "Target", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Commits) != 1 || result.Commits[0].Subject != "target exists" {
		t.Fatalf("worktree line drift = %+v", result)
	}
}

func TestHistoryHonorsContextCancellation(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.go"), []byte("package p\nfunc Target() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	q := indexedAt(t, root)
	shadowGitWithBlockingShim(t, 10*time.Second)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	type answer struct {
		result HistoryResult
		err    error
	}
	done := make(chan answer, 1)
	go func() { result, err := q.History(ctx, root, "Target", 10); done <- answer{result, err} }()
	time.Sleep(200 * time.Millisecond)
	cancel()
	select {
	case r := <-done:
		if r.err != nil {
			t.Fatal(r.err)
		}
		if r.result.Complete || r.result.Reason != "cancelled" || len(r.result.Commits) != 0 {
			t.Fatalf("cancelled = %+v", r.result)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("History did not cancel its Git subprocess")
	}
}

func shadowGitWithBlockingShim(t *testing.T, d time.Duration) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX executable shim")
	}
	dir := t.TempDir()
	script := fmt.Sprintf("#!/bin/sh\nexec sleep %d\n", int(d.Seconds()))
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}
