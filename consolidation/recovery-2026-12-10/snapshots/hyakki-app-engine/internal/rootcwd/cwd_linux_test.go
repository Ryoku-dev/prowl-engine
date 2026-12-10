//go:build linux

package rootcwd

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestGitUsesPinnedDirectoryAfterPathRetarget(t *testing.T) {
	base := t.TempDir()
	original := filepath.Join(base, "project")
	replacement := filepath.Join(base, "replacement")
	for dir, name := range map[string]string{original: "original.txt", replacement: "replacement.txt"} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("git", "init", "-q", dir)
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git init: %s: %v", output, err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte("content"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	root, err := os.OpenRoot(original)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	cmd := exec.Command("git", "ls-files", "--others", "--exclude-standard")
	closeDir, err := Bind(cmd, root, original, true)
	if err != nil {
		t.Fatal(err)
	}
	defer closeDir()
	if err := os.Rename(original, filepath.Join(base, "moved")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(replacement, original); err != nil {
		t.Fatal(err)
	}
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git: %s: %v", output, err)
	}
	if strings.TrimSpace(string(output)) != "original.txt" {
		t.Fatalf("git listed %q", output)
	}
}

func TestBoundGitRejectsEnvironmentRepositoryRedirect(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "project")
	other := filepath.Join(base, "other")
	for dir, name := range map[string]string{root: "original.txt", other: "outside.txt"} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("git", "init", "-q", dir)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git init: %s: %v", out, err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte("content"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	pinned, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer pinned.Close()
	cmd := exec.Command("git", "ls-files", "--others", "--exclude-standard")
	cmd.Env = append(os.Environ(), "GIT_DIR="+filepath.Join(other, ".git"), "GIT_WORK_TREE="+other)
	closeDir, err := Bind(cmd, pinned, root, true)
	if err != nil {
		t.Fatal(err)
	}
	defer closeDir()
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git: %s: %v", out, err)
	}
	if strings.TrimSpace(string(out)) != "original.txt" {
		t.Fatalf("git listed redirected repository: %q", out)
	}
}

func TestBoundGitReportsRelativeToNestedProject(t *testing.T) {
	base := t.TempDir()
	cmd := exec.Command("git", "init", "-q", base)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %s: %v", out, err)
	}
	root := filepath.Join(base, "nested")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "inside.txt"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "outside.txt"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	pinned, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer pinned.Close()
	git := exec.Command("git", "ls-files", "--others", "--exclude-standard", "--", ".")
	closeDir, err := Bind(git, pinned, root, true)
	if err != nil {
		t.Fatal(err)
	}
	defer closeDir()
	out, err := git.CombinedOutput()
	if err != nil {
		t.Fatalf("git: %s: %v", out, err)
	}
	if strings.TrimSpace(string(out)) != "inside.txt" {
		t.Fatalf("git returned %q", out)
	}
}

func TestBoundGitNestedTrackedChanges(t *testing.T) {
	base := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		out, err := exec.Command("git", args...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s: %v", args, out, err)
		}
	}
	run("init", "-q", base)
	root := filepath.Join(base, "nested")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(root, "tracked.txt")
	if err := os.WriteFile(file, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	run("-C", base, "add", ".")
	run("-C", base, "-c", "user.name=test", "-c", "user.email=test@example.com", "commit", "-qm", "init")
	if err := os.WriteFile(file, []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	pinned, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer pinned.Close()
	git := exec.Command("git", "diff", "--relative", "--name-only", "--", ".")
	closeDir, err := Bind(git, pinned, root, true)
	if err != nil {
		t.Fatal(err)
	}
	defer closeDir()
	out, err := git.CombinedOutput()
	if err != nil {
		t.Fatalf("git: %s: %v", out, err)
	}
	if strings.TrimSpace(string(out)) != "tracked.txt" {
		t.Fatalf("git returned %q", out)
	}
}

func TestBoundGitDoesNotRunConfiguredFsmonitor(t *testing.T) {
	root := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		out, err := exec.Command("git", args...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s: %v", args, out, err)
		}
	}
	run("init", "-q", root)
	if err := os.WriteFile(filepath.Join(root, "file.txt"), []byte("test"), 0600); err != nil {
		t.Fatal(err)
	}
	run("-C", root, "add", "file.txt")
	marker := filepath.Join(t.TempDir(), "executed")
	hook := filepath.Join(t.TempDir(), "fsmonitor")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\ntouch '"+marker+"'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	run("-C", root, "config", "core.fsmonitor", hook)
	pinned, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer pinned.Close()
	git := exec.Command("git", "status", "--porcelain")
	closeDir, err := Bind(git, pinned, root, true)
	if err != nil {
		t.Fatal(err)
	}
	defer closeDir()
	if out, err := git.CombinedOutput(); err != nil {
		t.Fatalf("git status: %s: %v", out, err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("configured monitor ran: %v", err)
	}
}

func TestBoundGitIgnoresCoreWorktreeRedirect(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "project")
	other := filepath.Join(base, "other")
	for _, d := range []string{root, other} {
		if err := os.Mkdir(d, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := exec.Command("git", "init", "-q", root).CombinedOutput(); err != nil {
		t.Fatalf("git init: %s: %v", out, err)
	}
	for p, data := range map[string]string{filepath.Join(root, "inside.txt"): "in", filepath.Join(other, "outside.txt"): "out"} {
		if err := os.WriteFile(p, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := exec.Command("git", "-C", root, "config", "core.worktree", other).CombinedOutput(); err != nil {
		t.Fatalf("git config: %s: %v", out, err)
	}
	pinned, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer pinned.Close()
	cmd := exec.Command("git", "ls-files", "--others", "--exclude-standard")
	closeDir, err := Bind(cmd, pinned, root, true)
	if err != nil {
		t.Fatal(err)
	}
	defer closeDir()
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git: %s: %v", out, err)
	}
	if strings.TrimSpace(string(out)) != "inside.txt" {
		t.Fatalf("git listed redirected worktree: %q", out)
	}
}

func TestBoundGitSupportsLinkedWorktree(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "repo")
	linked := filepath.Join(base, "linked")
	run := func(args ...string) {
		t.Helper()
		out, err := exec.Command("git", args...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s: %v", args, out, err)
		}
	}
	run("init", "-q", root)
	if err := os.WriteFile(filepath.Join(root, "tracked.txt"), []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	run("-C", root, "add", ".")
	run("-C", root, "-c", "user.name=test", "-c", "user.email=test@example.com", "commit", "-qm", "init")
	run("-C", root, "worktree", "add", "-q", "-b", "testing", linked)
	if err := os.WriteFile(filepath.Join(linked, "tracked.txt"), []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	pinned, err := os.OpenRoot(linked)
	if err != nil {
		t.Fatal(err)
	}
	defer pinned.Close()
	cmd := exec.Command("git", "diff", "--relative", "--name-only", "--", ".")
	closeDir, err := Bind(cmd, pinned, linked, true)
	if err != nil {
		t.Fatal(err)
	}
	defer closeDir()
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git: %s: %v", out, err)
	}
	if strings.TrimSpace(string(out)) != "tracked.txt" {
		t.Fatalf("linked worktree returned %q", out)
	}
}

func TestBoundGitSupportsNestedLinkedWorktree(t *testing.T) {
	base := t.TempDir()
	repo := filepath.Join(base, "repo")
	linked := filepath.Join(base, "linked")
	run := func(args ...string) {
		t.Helper()
		out, err := exec.Command("git", args...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s: %v", args, out, err)
		}
	}
	run("init", "-q", repo)
	if err := os.Mkdir(filepath.Join(repo, "sub"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "sub", "tracked.txt"), []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	run("-C", repo, "add", ".")
	run("-C", repo, "-c", "user.name=test", "-c", "user.email=test@example.com", "commit", "-qm", "init")
	run("-C", repo, "worktree", "add", "-q", "-b", "testing", linked)
	root := filepath.Join(linked, "sub")
	if err := os.WriteFile(filepath.Join(root, "tracked.txt"), []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	pinned, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer pinned.Close()
	git := exec.Command("git", "diff", "--relative", "--name-only", "--", ".")
	closeDir, err := Bind(git, pinned, root, true)
	if err != nil {
		t.Fatal(err)
	}
	defer closeDir()
	out, err := git.CombinedOutput()
	if err != nil {
		t.Fatalf("git diff: %s: %v", out, err)
	}
	if strings.TrimSpace(string(out)) != "tracked.txt" {
		t.Fatalf("nested linked worktree returned %q", out)
	}
}
