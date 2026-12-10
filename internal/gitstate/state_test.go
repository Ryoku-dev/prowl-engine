package gitstate

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func git(t *testing.T, root string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "core.hooksPath=" + os.DevNull, "-c", "core.fsmonitor=false", "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid"}, args...)...)
	cmd.Dir = root
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "GIT_") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	cmd.Env = append(cmd.Env, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}
func put(t *testing.T, root, path, body string) {
	t.Helper()
	full := filepath.Join(root, path)
	if err := os.MkdirAll(filepath.Dir(full), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
}
func fixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	git(t, root, "init", "-b", "main")
	put(t, root, "task.go", "initial\n")
	put(t, root, "other.go", "initial\n")
	git(t, root, "add", "task.go", "other.go")
	git(t, root, "commit", "-m", "initial")
	return root
}
func inspect(t *testing.T, root string) Snapshot {
	t.Helper()
	s, err := Inspect(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	return s
}
func hasBlock(out Preflight, code string) bool {
	for _, b := range out.Blockers {
		if b.Code == code {
			return true
		}
	}
	return false
}

func TestCommitPreflightChecksWholeIndexAndExactCandidate(t *testing.T) {
	root := fixture(t)
	put(t, root, "task.go", "staged task\n")
	put(t, root, "other.go", "unrelated staged change\n")
	git(t, root, "add", "task.go", "other.go")
	put(t, root, "task.go", "different final worktree\n")
	before, err := os.ReadFile(filepath.Join(root, ".git", "index"))
	if err != nil {
		t.Fatal(err)
	}
	s := inspect(t, root)
	if s.Counts.Partial != 1 {
		t.Fatalf("partial staging hidden: %+v", s.Counts)
	}
	denied, err := Check(s, Request{Action: "commit", Expect: s.CandidateID, Owned: []string{"task.go"}})
	if err != nil {
		t.Fatal(err)
	}
	if denied.OK || !hasBlock(denied, "unrelated_staged_paths") {
		t.Fatalf("foreign staged file permitted: %+v", denied)
	}
	allowed, err := Check(s, Request{Action: "commit", Expect: s.CandidateID, Owned: []string{"task.go", "other.go"}})
	if err != nil {
		t.Fatal(err)
	}
	if !allowed.OK || !strings.Contains(allowed.Authorization, "not evaluated") || !strings.Contains(allowed.Ownership, "cannot prove") {
		t.Fatalf("mechanical check implied authorization: %+v", allowed)
	}
	after, err := os.ReadFile(filepath.Join(root, ".git", "index"))
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("read-only inspection rewrote index: %v", err)
	}
	put(t, root, "task.go", "new staged candidate\n")
	git(t, root, "add", "task.go")
	fresh := inspect(t, root)
	stale, err := Check(fresh, Request{Action: "commit", Expect: s.CandidateID, Owned: []string{"task.go", "other.go"}})
	if err != nil {
		t.Fatal(err)
	}
	if stale.OK || !hasBlock(stale, "stale_candidate") || fresh.IndexID == s.IndexID {
		t.Fatalf("old index candidate accepted: %+v", stale)
	}
}

func TestSnapshotFromNestedProjectIsRepositoryWideAndPaginated(t *testing.T) {
	root := fixture(t)
	put(t, root, "nested/task.go", "task\n")
	put(t, root, "sibling\nwith\ttabs.go", "foreign\n")
	s := inspect(t, filepath.Join(root, "nested"))
	if s.Root != root || s.Counts.Untracked != 2 {
		t.Fatalf("nested inspection hid sibling state: %+v", s)
	}
	first, err := s.Page(1, "")
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.Page(1, first.NextAfter)
	if err != nil {
		t.Fatal(err)
	}
	if first.Remaining != 1 || second.Remaining != 0 || len(second.Paths) != 1 || second.Paths[0].Path != "sibling\nwith\ttabs.go" || first.CandidateID != second.CandidateID {
		t.Fatalf("literal pagination lost state: %+v / %+v", first, second)
	}
	if _, err := Check(first, Request{Action: "commit", Expect: s.CandidateID, Owned: []string{"nested/task.go"}}); err == nil {
		t.Fatal("paginated inspection used as full scope proof")
	}
}

func TestInspectionDoesNotBorrowEnvironmentOrExecuteFSMonitor(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fsmonitor fixture")
	}
	root := fixture(t)
	other := fixture(t)
	sentinel := filepath.Join(root, "executed")
	script := filepath.Join(t.TempDir(), "monitor")
	if err := os.WriteFile(script, []byte("#!/bin/sh\ntouch '"+sentinel+"'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	git(t, root, "config", "core.fsmonitor", script)
	put(t, root, "task.go", "local work\n")
	git(t, root, "add", "task.go")
	t.Setenv("GIT_DIR", filepath.Join(other, ".git"))
	t.Setenv("GIT_WORK_TREE", other)
	t.Setenv("GIT_INDEX_FILE", filepath.Join(other, ".git", "index"))
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "core.fsmonitor")
	t.Setenv("GIT_CONFIG_VALUE_0", script)
	s := inspect(t, root)
	if s.Root != root || s.Counts.Staged != 1 {
		t.Fatalf("Git evidence redirected: %+v", s)
	}
	if _, err := os.Stat(sentinel); !os.IsNotExist(err) {
		t.Fatalf("repository command executed: %v", err)
	}
}

func TestUnbornAndLinkedWorktreeCandidates(t *testing.T) {
	root := t.TempDir()
	git(t, root, "init", "-b", "main")
	put(t, root, "first.go", "first\n")
	git(t, root, "add", "first.go")
	s := inspect(t, root)
	if !s.Unborn || s.Head != "" {
		t.Fatalf("unborn identity fabricated: %+v", s)
	}
	checked, err := Check(s, Request{Action: "commit", Expect: s.CandidateID, Owned: []string{"first.go"}})
	if err != nil || !checked.OK {
		t.Fatalf("first commit rejected: %+v %v", checked, err)
	}
	git(t, root, "commit", "-m", "first")
	linked := filepath.Join(t.TempDir(), "linked")
	git(t, root, "worktree", "add", "-b", "worker", linked)
	a := inspect(t, root)
	b := inspect(t, linked)
	if b.Root != linked || b.Branch != "worker" || a.CandidateID == b.CandidateID || b.GitDir == a.GitDir {
		t.Fatalf("linked worktree identity collapsed: %+v / %+v", a, b)
	}
	git(t, linked, "checkout", "--detach")
	detached := inspect(t, linked)
	if !detached.Detached {
		t.Fatal("detached HEAD hidden")
	}
}

func TestPublishRequiresExactSourceAndExplicitLocalDestination(t *testing.T) {
	root := fixture(t)
	git(t, root, "remote", "add", "origin", "https://example.invalid/never-contact.git")
	s := inspect(t, root)
	request := Request{Action: "publish", Expect: s.CandidateID, Source: s.Head, Remote: "origin", Target: "refs/heads/task"}
	checked, err := Check(s, request)
	if err != nil || !checked.OK || !strings.Contains(checked.RemoteState, "not checked") {
		t.Fatalf("publish preflight invented delivery: %+v %v", checked, err)
	}
	request.Source = strings.Repeat("0", len(s.Head))
	checked, err = Check(s, request)
	if err != nil || checked.OK || !hasBlock(checked, "source_not_current_head") {
		t.Fatalf("different source permitted: %+v %v", checked, err)
	}
	request.Source = s.Head
	request.Remote = "missing"
	checked, err = Check(s, request)
	if err != nil || !hasBlock(checked, "unknown_remote_alias") {
		t.Fatalf("unknown destination permitted: %+v %v", checked, err)
	}
	for _, target := range []string{"main", "refs/heads/../main", "refs/heads/a.lock/b", "refs/heads/task:other", "refs/heads/.hidden"} {
		request.Target = target
		if request.Validate() == nil {
			t.Fatalf("unsafe target accepted: %q", target)
		}
	}
}

func TestActualMergeConflictAndOperationBlockPreflight(t *testing.T) {
	root := fixture(t)
	git(t, root, "checkout", "-b", "incoming")
	put(t, root, "task.go", "incoming\n")
	git(t, root, "add", "task.go")
	git(t, root, "commit", "-m", "incoming")
	git(t, root, "checkout", "main")
	put(t, root, "task.go", "main\n")
	git(t, root, "add", "task.go")
	git(t, root, "commit", "-m", "main")
	cmd := exec.Command("git", "-c", "core.hooksPath="+os.DevNull, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "merge", "incoming")
	cmd.Dir = root
	if err := cmd.Run(); err == nil {
		t.Fatal("fixture did not conflict")
	}
	s := inspect(t, root)
	checked, err := Check(s, Request{Action: "commit", Expect: s.CandidateID, Owned: []string{"task.go"}})
	if err != nil || checked.OK || !hasBlock(checked, "unresolved_conflicts") || !hasBlock(checked, "operation_in_progress") {
		t.Fatalf("merge operation was not blocked: %+v %v", checked, err)
	}
}

func TestCandidateDoesNotClaimUnstagedBodySnapshot(t *testing.T) {
	root := fixture(t)
	put(t, root, "task.go", "worktree one\n")
	first := inspect(t, root)
	put(t, root, "task.go", "worktree two\n")
	second := inspect(t, root)
	if first.IndexID != second.IndexID || first.CandidateID != second.CandidateID || !strings.Contains(second.Notice, "not unstaged/untracked file bodies") {
		t.Fatal("candidate no longer describes its explicit index-only content boundary")
	}
}

func TestStagedDeletionRetainedAsUntrackedIsOneLiteralPath(t *testing.T) {
	root := fixture(t)
	git(t, root, "rm", "--cached", "task.go")
	s := inspect(t, root)
	if len(s.Paths) != 1 || s.Paths[0].Path != "task.go" || !s.Paths[0].Staged || !s.Paths[0].Untracked || s.Paths[0].Index != "D" || s.Counts.Staged != 1 || s.Counts.Untracked != 1 {
		t.Fatalf("staged deletion/untracked record lost: %+v", s)
	}
	checked, err := Check(s, Request{Action: "commit", Expect: s.CandidateID, Owned: []string{"task.go"}})
	if err != nil || !checked.OK {
		t.Fatalf("valid staged deletion cannot be inspected: %+v %v", checked, err)
	}
}

func TestGoneUpstreamDoesNotPreventLocalCommitInspection(t *testing.T) {
	root := fixture(t)
	git(t, root, "remote", "add", "origin", "https://example.invalid/no-network.git")
	git(t, root, "update-ref", "refs/remotes/origin/main", "HEAD")
	git(t, root, "branch", "--set-upstream-to=origin/main")
	present := inspect(t, root)
	if present.Upstream == nil || present.Upstream.OID == "" {
		t.Fatalf("local upstream OID absent: %+v", present)
	}
	git(t, root, "update-ref", "-d", "refs/remotes/origin/main")
	put(t, root, "task.go", "local task\n")
	git(t, root, "add", "task.go")
	gone := inspect(t, root)
	if gone.Upstream == nil || gone.Upstream.OID != "" || !strings.Contains(gone.Upstream.Freshness, "missing") {
		t.Fatalf("gone upstream not represented honestly: %+v", gone)
	}
	checked, err := Check(gone, Request{Action: "commit", Expect: gone.CandidateID, Owned: []string{"task.go"}})
	if err != nil || !checked.OK {
		t.Fatalf("gone upstream blocked unrelated local work: %+v %v", checked, err)
	}
}

func TestCandidateTracksModeAndRenamePathScope(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX mode fixture")
	}
	root := fixture(t)
	git(t, root, "update-index", "--chmod=+x", "task.go")
	s := inspect(t, root)
	if s.Counts.Staged != 1 || s.Paths[0].IndexMode != "100755" {
		t.Fatalf("mode-only staged candidate lost: %+v", s)
	}
	git(t, root, "mv", "task.go", "renamed.go")
	renamed := inspect(t, root)
	blocked, err := Check(renamed, Request{Action: "commit", Expect: renamed.CandidateID, Owned: []string{"renamed.go"}})
	if err != nil || !hasBlock(blocked, "unrelated_staged_paths") {
		t.Fatalf("rename silently claimed old path: %+v %v", blocked, err)
	}
	complete, err := Check(renamed, Request{Action: "commit", Expect: renamed.CandidateID, Owned: []string{"renamed.go", "task.go"}})
	if err != nil || !complete.OK {
		t.Fatalf("literal rename scope failed: %+v %v", complete, err)
	}
}

func TestSHA256RepositoryRetainsFullObjectIdentities(t *testing.T) {
	root := t.TempDir()
	git(t, root, "init", "--object-format=sha256", "-b", "main")
	put(t, root, "task.go", "initial\n")
	git(t, root, "add", "task.go")
	git(t, root, "commit", "-m", "initial")
	put(t, root, "task.go", "staged\n")
	git(t, root, "add", "task.go")
	s := inspect(t, root)
	if len(s.Head) != 64 || len(s.Paths) != 1 || len(s.Paths[0].IndexOID) != 64 {
		t.Fatalf("SHA256 Git identities truncated: %+v", s)
	}
}
