//go:build linux

package review

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestPinnedGitWorkspaceSurvivesPathReplacement(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "repo")
	git := func(dir string, args ...string) {
		t.Helper()
		c := exec.Command("git", args...)
		c.Dir = dir
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s: %v", args, out, err)
		}
	}
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	git(root, "init", "-q")
	git(root, "config", "user.name", "Test")
	git(root, "config", "user.email", "test@example.invalid")
	if err := os.WriteFile(filepath.Join(root, "file.txt"), []byte("original\n"), 0600); err != nil {
		t.Fatal(err)
	}
	git(root, "add", "file.txt")
	git(root, "commit", "-qm", "original")
	linked := filepath.Join(base, "linked")
	git(root, "worktree", "add", "-qb", "linked-test", linked)
	for _, dir := range []string{root, linked} {
		t.Run(filepath.Base(dir), func(t *testing.T) {
			handle, err := os.Open(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer handle.Close()
			moved := dir + "-moved"
			if err := os.Rename(dir, moved); err != nil {
				t.Fatal(err)
			}
			defer func() { _ = os.RemoveAll(dir); _ = os.Rename(moved, dir) }()
			if err := os.Mkdir(dir, 0700); err != nil {
				t.Fatal(err)
			}
			git(dir, "init", "-q")
			git(dir, "config", "user.name", "Test")
			git(dir, "config", "user.email", "test@example.invalid")
			if err := os.WriteFile(filepath.Join(dir, "file.txt"), []byte("replacement\n"), 0600); err != nil {
				t.Fatal(err)
			}
			git(dir, "add", "file.txt")
			git(dir, "commit", "-qm", "replacement")
			runner := ExecGit{WorkspaceRoot: dir, WorkspaceHandle: handle}
			out, err := runner.Output(context.Background(), dir, 1<<20, "rev-parse", "HEAD")
			if err != nil {
				t.Fatalf("pinned git: %v", err)
			}
			c := exec.Command("git", "rev-parse", "HEAD")
			c.Dir = dir
			replacement, err := c.Output()
			if err != nil {
				t.Fatal(err)
			}
			if strings.TrimSpace(string(out)) == strings.TrimSpace(string(replacement)) {
				t.Fatal("git executed in replacement workspace")
			}
			if err := os.WriteFile(filepath.Join(moved, "file.txt"), []byte("modified original\n"), 0600); err != nil {
				t.Fatal(err)
			}
			status, err := runner.Output(context.Background(), dir, 1<<20, "status", "--short", "--", "file.txt")
			if err != nil || !strings.Contains(string(status), "file.txt") {
				t.Fatalf("relative pathspec in pinned workspace: %s, %v", status, err)
			}
		})
	}
}
