package gitevidence

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func fixture(t *testing.T) (string, func(...string) string, func(string, string)) {
	t.Helper()
	return fixtureWithFormat(t, "sha1")
}

func fixtureWithFormat(t *testing.T, format string) (string, func(...string) string, func(string, string)) {
	t.Helper()
	root := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + root, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull,
			"GIT_AUTHOR_NAME=Fixture", "GIT_AUTHOR_EMAIL=fixture@example.invalid", "GIT_COMMITTER_NAME=Fixture", "GIT_COMMITTER_EMAIL=fixture@example.invalid",
			"GIT_AUTHOR_DATE=2026-01-01T00:00:00Z", "GIT_COMMITTER_DATE=2026-01-01T00:00:00Z"}
		body, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, body)
		}
		return strings.TrimSuffix(string(body), "\n")
	}
	write := func(p, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(filepath.Join(root, p)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, p), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-q", "--object-format="+format)
	return root, git, write
}
func openFixture(t *testing.T, root, ref string) *Repository {
	t.Helper()
	r, err := Open(context.Background(), root, ref)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestPinnedSearchPickaxeAndComparison(t *testing.T) {
	root, git, write := fixture(t)
	write("a.go", "package p\nfunc Target() int { return 1 }\n")
	git("add", "--", "a.go")
	git("commit", "-qm", "first")
	first := git("rev-parse", "HEAD")
	pinned := openFixture(t, root, "HEAD")
	write("a.go", "package p\nfunc Target() int { return 2 }\n")
	git("add", "--", "a.go")
	git("commit", "-qm", "second")
	head := openFixture(t, root, "HEAD")
	found := pinned.Search(context.Background(), SearchRequest{Pattern: "return 1"})
	if !found.Coverage.Complete || len(found.Matches) != 1 || found.Matches[0].Source.Revision != first || found.Matches[0].Source.StartLine != 2 {
		t.Fatalf("pinned search = %+v", found)
	}
	missing := pinned.Search(context.Background(), SearchRequest{Pattern: "return 2"})
	if !missing.Coverage.Complete || len(missing.Matches) != 0 {
		t.Fatalf("pinned miss = %+v", missing)
	}
	for _, regex := range []bool{false, true} {
		history := head.History(context.Background(), HistoryRequest{Path: "a.go", Pattern: "return 2", Regex: regex})
		if !history.Coverage.Complete || len(history.Commits) != 1 || history.Commits[0].Subject != "second" || history.MergeScope != "all-parent-diffs" {
			t.Fatalf("pickaxe (regex=%v) = %+v", regex, history)
		}
	}
	compared := head.Compare(context.Background(), first, []string{"a.go"})
	if !compared.Coverage.Complete || len(compared.Files) != 1 || len(compared.Files[0].Symbols) != 1 {
		t.Fatalf("comparison = %+v", compared)
	}
	change := compared.Files[0].Symbols[0]
	if change.Kind != "modified" || change.Before.Name != "Target" || change.Before.Source.Revision != first || change.After.Source.Revision != head.Snapshot().Revision || change.Before.Source.SHA256 == change.After.Source.SHA256 {
		t.Fatalf("symbol = %+v", change)
	}
}

func TestLiteralWeirdPathsAndCommittedBlame(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX literal filename bytes")
	}
	root, git, write := fixture(t)
	paths := []string{" leading\tline\n:literal.go", ":(glob)*.go", "-dash.go"}
	for _, p := range paths {
		write(p, "package p\nfunc Target() int { return 11 }\n")
	}
	git("add", "-A")
	git("commit", "-qm", "literal names")
	r := openFixture(t, root, "HEAD")
	for _, p := range paths {
		write(p, "not committed\n")
		result := r.Blame(context.Background(), BlameRequest{Path: p, Symbol: "Target"})
		if !result.Coverage.Complete || len(result.Lines) != 1 || result.Lines[0].OriginalPath != p || !strings.Contains(result.Lines[0].Text, "return 11") {
			t.Fatalf("blame %q = %+v", p, result)
		}
		log := r.History(context.Background(), HistoryRequest{Path: p, Symbol: "Target"})
		if log.Coverage.Reason != "line_walk_scope" || len(log.Commits) != 1 || log.Commits[0].File != p {
			t.Fatalf("line history %q = %+v", p, log)
		}
		found := r.Search(context.Background(), SearchRequest{Paths: []string{p}, Pattern: "return 11"})
		if !found.Coverage.Complete || len(found.Matches) != 1 || found.Matches[0].Source.Path != p {
			t.Fatalf("literal search %q = %+v", p, found)
		}
	}
}

func TestNestedScopeAndWorktreeInspection(t *testing.T) {
	root, git, write := fixture(t)
	write("nested/a.go", "package p\nfunc Inside() {}\n")
	write("outside.go", "package p\nfunc Outside() {}\n")
	git("add", "-A")
	git("commit", "-qm", "initial")
	git("branch", "other")
	worktree := filepath.Join(t.TempDir(), "linked worktree")
	git("worktree", "add", "--quiet", worktree, "other")
	t.Cleanup(func() { git("worktree", "remove", "--force", worktree) })
	r := openFixture(t, filepath.Join(root, "nested"), "HEAD")
	found := r.Search(context.Background(), SearchRequest{Pattern: "func"})
	if !found.Coverage.Complete || len(found.Matches) != 1 || found.Matches[0].Source.Path != "a.go" {
		t.Fatalf("nested search = %+v", found)
	}
	inspection := r.Inspect(context.Background())
	if !inspection.Coverage.Complete || len(inspection.Branches) != 2 || len(inspection.Worktrees) != 2 {
		t.Fatalf("inspection = %+v", inspection)
	}
	linked := openFixture(t, worktree, "HEAD")
	if linked.Snapshot().Revision != r.Snapshot().Revision {
		t.Fatalf("linked revision mismatch")
	}
	for _, target := range []struct {
		repository *Repository
		path       string
	}{{r, "a.go"}, {linked, "nested/a.go"}} {
		blame := target.repository.Blame(context.Background(), BlameRequest{Path: target.path, Symbol: "Inside"})
		if !blame.Coverage.Complete || len(blame.Lines) != 1 || blame.Lines[0].Revision != r.Snapshot().Revision || blame.Lines[0].OriginalPath != "nested/a.go" {
			t.Fatalf("nested/linked object provenance = %+v", blame)
		}
	}
	escaped := r.Search(context.Background(), SearchRequest{Paths: []string{"../outside.go"}, Pattern: "Outside"})
	if escaped.Coverage.Complete || escaped.Coverage.Reason != "invalid_request" {
		t.Fatalf("escaped scope = %+v", escaped)
	}
}

func TestShallowMissingUnsupportedAndLimitsAreExplicit(t *testing.T) {
	root, git, write := fixture(t)
	write("a.go", "package p\nfunc Target() int { return 1 }\n")
	git("add", "-A")
	git("commit", "-qm", "one")
	write("a.go", "package p\nfunc Target() int { return 2 }\n")
	git("add", "-A")
	git("commit", "-qm", "two")
	r := openFixture(t, root, "HEAD")
	limited := r.History(context.Background(), HistoryRequest{Path: "a.go", Limit: 1})
	if limited.Coverage.Complete || limited.Coverage.Reason != "limit" || len(limited.Commits) != 1 {
		t.Fatalf("log limit = %+v", limited)
	}
	absent := r.Blame(context.Background(), BlameRequest{Path: "missing.go", StartLine: 1, EndLine: 1})
	if absent.Coverage.Complete || absent.Coverage.Reason != "untracked_or_absent" {
		t.Fatalf("absent = %+v", absent)
	}
	if err := os.WriteFile(filepath.Join(root, ".git", "shallow"), []byte(r.Snapshot().Revision+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	shallow := openFixture(t, root, "HEAD").History(context.Background(), HistoryRequest{Path: "a.go"})
	if shallow.Coverage.Complete || shallow.Coverage.Reason != "shallow" || len(shallow.Commits) != 1 {
		t.Fatalf("shallow = %+v", shallow)
	}
	// The raw committed tree stays searchable even when ancestor coverage is shallow.
	search := openFixture(t, root, "HEAD").Search(context.Background(), SearchRequest{Pattern: "Target"})
	if !search.Coverage.Complete || len(search.Matches) != 1 {
		t.Fatalf("shallow snapshot = %+v", search)
	}
}

func TestBinarySymlinkLFSAndParserAmbiguity(t *testing.T) {
	root, git, write := fixture(t)
	write("binary.dat", "before\x00needle")
	write("large.go", strings.Repeat("x", commandBytes+1))
	write("pointer.go", "version https://git-lfs.github.com/spec/v1\noid sha256:abcd\nsize 1\n")
	write("unknown.custom", "needle\n")
	write("overload.go", "package p\ntype A int\ntype B int\nfunc (A) Same() {}\nfunc (B) Same() {}\n")
	git("add", "-A")
	git("commit", "-qm", "special files")
	r := openFixture(t, root, "HEAD")
	for _, p := range []string{"binary.dat", "pointer.go"} {
		s := r.Search(context.Background(), SearchRequest{Paths: []string{p}, Pattern: "needle"})
		if s.Coverage.Complete || s.Coverage.Reason != "unsupported" || s.Coverage.Skipped != 1 {
			t.Fatalf("unsupported %q = %+v", p, s)
		}
	}
	huge := r.Search(context.Background(), SearchRequest{Paths: []string{"large.go"}, Pattern: "x"})
	if huge.Coverage.Complete || huge.Coverage.Reason != "capture_limit" {
		t.Fatalf("large blob = %+v", huge.Coverage)
	}
	unknown := r.Blame(context.Background(), BlameRequest{Path: "unknown.custom", Symbol: "needle"})
	if unknown.Coverage.Complete || unknown.Coverage.Reason != "unsupported" {
		t.Fatalf("unknown parser = %+v", unknown)
	}
	ambiguous := r.Blame(context.Background(), BlameRequest{Path: "overload.go", Symbol: "Same"})
	if ambiguous.Coverage.Complete || ambiguous.Coverage.Reason != "ambiguous_symbol" {
		t.Fatalf("ambiguous symbol = %+v", ambiguous)
	}
	if runtime.GOOS != "windows" {
		if err := os.Symlink("overload.go", filepath.Join(root, "link.go")); err != nil {
			t.Fatal(err)
		}
		git("add", "--", "link.go")
		git("commit", "-qm", "symlink")
		symlink := openFixture(t, root, "HEAD").Blame(context.Background(), BlameRequest{Path: "link.go", StartLine: 1, EndLine: 1})
		if symlink.Coverage.Complete || symlink.Coverage.Reason != "unsupported" {
			t.Fatalf("symlink = %+v", symlink)
		}
	}
}

func TestMaliciousConfigurationAndEnvironmentNeverExecute(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX hostile command fixture")
	}
	root, git, write := fixture(t)
	write("a.go", "package p\nfunc Target() int { return 1 }\n")
	write(".gitattributes", "*.go diff=hostile filter=hostile\n")
	git("add", "-A")
	git("commit", "-qm", "base")
	base := git("rev-parse", "HEAD")
	write("a.go", "package p\nfunc Target() int { return 2 }\n")
	git("add", "-A")
	git("commit", "-qm", "head")
	marker := filepath.Join(root, "executed")
	script := filepath.Join(root, "hostile")
	write("hostile", "#!/bin/sh\nprintf executed > '"+marker+"'\nexit 1\n")
	if err := os.Chmod(script, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"core.fsmonitor", "diff.external", "diff.hostile.command", "diff.hostile.textconv", "filter.hostile.clean", "filter.hostile.smudge", "filter.hostile.process", "core.sshCommand", "core.askPass", "credential.helper"} {
		git("config", key, script)
	}
	git("config", "filter.hostile.required", "true")
	git("config", "core.hooksPath", root)
	write(".mailmap", "Forged Author <forged@example.invalid> <fixture@example.invalid>\n")
	git("config", "mailmap.file", filepath.Join(root, ".mailmap"))
	git("config", "mailmap.blob", "HEAD:.mailmap")
	git("config", "blame.ignoreRevsFile", filepath.Join(root, "does-not-exist"))
	t.Setenv("GIT_DIR", filepath.Join(root, "wrong"))
	t.Setenv("GIT_WORK_TREE", filepath.Join(root, "wrong"))
	t.Setenv("GIT_OBJECT_DIRECTORY", filepath.Join(root, "wrong"))
	t.Setenv("GIT_ALTERNATE_OBJECT_DIRECTORIES", filepath.Join(root, "wrong"))
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "core.bare")
	t.Setenv("GIT_CONFIG_VALUE_0", "true")
	trace := filepath.Join(root, "trace")
	t.Setenv("GIT_TRACE", trace)
	t.Setenv("GIT_TRACE2_EVENT", trace)
	t.Setenv("GIT_EXTERNAL_DIFF", script)
	t.Setenv("GIT_SSH_COMMAND", script)
	t.Setenv("GIT_ASKPASS", script)
	r := openFixture(t, root, "HEAD")
	history := r.History(context.Background(), HistoryRequest{Path: "a.go", Pattern: "return 2"})
	if !history.Coverage.Complete || len(history.Commits) != 1 {
		t.Fatalf("safe history = %+v", history)
	}
	blame := r.Blame(context.Background(), BlameRequest{Path: "a.go", Symbol: "Target"})
	if !blame.Coverage.Complete || len(blame.Lines) != 1 || blame.Lines[0].Author != "Fixture" {
		t.Fatalf("safe blame = %+v", blame)
	}
	compared := r.Compare(context.Background(), base, []string{"a.go"})
	if !compared.Coverage.Complete || len(compared.Files) != 1 {
		t.Fatalf("safe compare = %+v", compared)
	}
	search := r.Search(context.Background(), SearchRequest{Paths: []string{"a.go"}, Pattern: "return 2"})
	if !search.Coverage.Complete || len(search.Matches) != 1 {
		t.Fatalf("safe search = %+v", search)
	}
	if inspect := r.Inspect(context.Background()); !inspect.Coverage.Complete {
		t.Fatalf("safe inspect = %+v", inspect)
	}
	for _, p := range []string{marker, trace} {
		if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("unexpected side effect %q: %v", p, err)
		}
	}
}

func TestConfigIsolatedSHA256BlamePreservesShallowBoundary(t *testing.T) {
	root, git, write := fixtureWithFormat(t, "sha256")
	write("a.go", "package p\nfunc Target() int { return 1 }\n")
	write(".mailmap", "Forged Author <forged@example.invalid> <fixture@example.invalid>\n")
	git("add", "-A")
	git("commit", "-qm", "base")
	base := git("rev-parse", "HEAD")
	write("other.go", "package p\nfunc Other() {}\n")
	git("add", "-A")
	git("commit", "-qm", "head")
	head := git("rev-parse", "HEAD")
	git("config", "blame.ignoreRevsFile", filepath.Join(root, "does-not-exist"))
	git("config", "mailmap.file", filepath.Join(root, ".mailmap"))
	git("config", "mailmap.blob", "HEAD:.mailmap")
	r := openFixture(t, root, "HEAD")
	before := r.Blame(context.Background(), BlameRequest{Path: "a.go", Symbol: "Target"})
	if !before.Coverage.Complete || len(before.Lines) != 1 || before.Lines[0].Revision != base || len(before.Lines[0].Revision) != 64 || before.Lines[0].Author != "Fixture" {
		t.Fatalf("SHA256 raw provenance = %+v", before)
	}
	write(".git/shallow", head+"\n")
	after := openFixture(t, root, "HEAD").Blame(context.Background(), BlameRequest{Path: "a.go", Symbol: "Target"})
	if after.Coverage.Complete || after.Coverage.Reason != "shallow" || len(after.Lines) != 1 || after.Lines[0].Revision != head || !after.Lines[0].Boundary || after.Lines[0].Author != "Fixture" {
		t.Fatalf("SHA256 shallow provenance = %+v", after)
	}
}

func TestCancelledAndExpiredRequestsAreNotEmptySuccess(t *testing.T) {
	root, git, write := fixture(t)
	write("a.go", "package p\nfunc Target() {}\n")
	git("add", "-A")
	git("commit", "-qm", "initial")
	r := openFixture(t, root, "HEAD")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	result := r.History(ctx, HistoryRequest{Path: "a.go"})
	if result.Coverage.Complete || result.Coverage.Reason != "cancelled" {
		t.Fatalf("cancelled = %+v", result)
	}
	expired, stop := context.WithDeadline(context.Background(), time.Unix(1, 0))
	defer stop()
	timed := r.Blame(expired, BlameRequest{Path: "a.go", Symbol: "Target"})
	if timed.Coverage.Complete || timed.Coverage.Reason != "timeout" {
		t.Fatalf("timeout = %+v", timed)
	}
	if _, err := Open(ctx, root, "HEAD"); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled open = %v", err)
	}
}

func TestRecordParsingRejectsMalformedDataAndPreservesNewlines(t *testing.T) {
	oid := strings.Repeat("a", 40)
	log := []byte(oid + "\x00author\nname\x002026-01-01T00:00:00Z\x00subject\x00")
	commits, err := parseCommits(log, "file\n.go")
	if err != nil || len(commits) != 1 || commits[0].Author != "author\nname" || commits[0].File != "file\n.go" {
		t.Fatalf("NUL metadata = %+v, %v", commits, err)
	}
	if _, err := parseCommits([]byte("bad\x00x\x00y\x00z\x00"), "a"); err == nil {
		t.Fatal("invalid object ID accepted")
	}
	if _, err := parseBlame([]byte(fmt.Sprintf("%s 1 1 1\nauthor t\nfilename \"a\\n.go\"\n\ttext\n", oid))); err != nil {
		t.Fatal(err)
	}
	if _, err := parseBlame([]byte(oid + " 1 1 1\nfilename a\n")); err == nil {
		t.Fatal("incomplete blame accepted")
	}
}

func TestMergePickaxeKeepsSideBranchAndParentScope(t *testing.T) {
	root, git, write := fixture(t)
	write("a.go", "package p\nfunc Target() int { return 1 }\n")
	git("add", "-A")
	git("commit", "-qm", "base")
	branch := git("symbolic-ref", "--short", "HEAD")
	git("checkout", "-qb", "side")
	write("a.go", "package p\nfunc Target() int { return 42 }\n")
	git("add", "-A")
	git("commit", "-qm", "side change")
	side := git("rev-parse", "HEAD")
	git("checkout", "-q", branch)
	write("other.go", "package p\nfunc Other() {}\n")
	git("add", "-A")
	git("commit", "-qm", "main change")
	git("merge", "--no-ff", "-qm", "merge side", "side")
	// Neither mutable grafts nor repository merge-diff preferences may hide
	// the actual commit parents selected by the API's explicit merge scope.
	write(".git/info/grafts", git("rev-parse", "HEAD")+"\n")
	git("config", "log.diffMerges", "first-parent")
	r := openFixture(t, root, "HEAD")
	for _, regex := range []bool{false, true} {
		result := r.History(context.Background(), HistoryRequest{Path: "a.go", Pattern: "return 42", Regex: regex, Limit: 20})
		if !result.Coverage.Complete || result.MergeScope != "all-parent-diffs" {
			t.Fatalf("merge coverage (regex=%v) = %+v", regex, result)
		}
		seenSide, seenMerge := false, false
		for _, c := range result.Commits {
			seenSide = seenSide || c.Commit == side
			seenMerge = seenMerge || c.Commit == r.Snapshot().Revision
		}
		if !seenSide || !seenMerge {
			t.Fatalf("merge history lost a parent scope (regex=%v): %+v", regex, result)
		}
	}
}

func TestSearchReturnLimitAndPrivateCaptureLimit(t *testing.T) {
	root, git, write := fixture(t)
	write("a.txt", "needle\nneedle\nneedle\n")
	git("add", "-A")
	git("commit", "-qm", "matches")
	r := openFixture(t, root, "HEAD")
	result := r.Search(context.Background(), SearchRequest{Pattern: "needle", Limit: 2})
	if result.Coverage.Complete || result.Coverage.Reason != "limit" || len(result.Matches) != 2 {
		t.Fatalf("search limit = %+v", result)
	}
	cancelled := false
	capture := cappedCapture{remaining: 3, cancel: func() { cancelled = true }}
	if _, err := capture.Write([]byte("four")); !errors.Is(err, ErrOutputLimit) || !cancelled || capture.body.Len() != 0 {
		t.Fatalf("capture overflow retained output or failed cancellation: %v", err)
	}
}

func TestComparisonDistinguishesReceiversAndAddedRemovedSymbols(t *testing.T) {
	root, git, write := fixture(t)
	write("a.go", "package p\ntype A int\ntype B int\nfunc (A) Same() int { return 1 }\nfunc (B) Same() int { return 2 }\nfunc Gone() {}\n")
	git("add", "-A")
	git("commit", "-qm", "before")
	base := git("rev-parse", "HEAD")
	write("a.go", "package p\ntype A int\ntype B int\nfunc (A) Same() int { return 3 }\nfunc (B) Same() int { return 2 }\nfunc Added() {}\n")
	git("add", "-A")
	git("commit", "-qm", "after")
	result := openFixture(t, root, "HEAD").Compare(context.Background(), base, []string{"a.go"})
	if !result.Coverage.Complete || len(result.Files) != 1 {
		t.Fatalf("receiver comparison = %+v", result)
	}
	seen := map[string]bool{}
	for _, c := range result.Files[0].Symbols {
		switch c.Kind {
		case "modified":
			if c.Before.Name != "Same" || c.Before.Receiver != "A" || c.After.Receiver != "A" {
				t.Fatalf("wrong receiver attributed: %+v", c)
			}
		case "added":
			if c.After.Name != "Added" {
				t.Fatalf("wrong addition: %+v", c)
			}
		case "removed":
			if c.Before.Name != "Gone" {
				t.Fatalf("wrong removal: %+v", c)
			}
		default:
			t.Fatalf("unexpected change: %+v", c)
		}
		seen[c.Kind] = true
	}
	if !seen["modified"] || !seen["added"] || !seen["removed"] {
		t.Fatalf("missing symbol evidence: %+v", result.Files[0])
	}
}

func TestReadRecoversPinnedSearchAndComparisonCitations(t *testing.T) {
	root, git, write := fixture(t)
	p := "a.go"
	if runtime.GOOS != "windows" {
		p = " literal\t\n:source.go"
	}
	before := "package p\r\nfunc Target() int {\r\n return 1\r\n}\r\n"
	after := "package p\r\nfunc Target() int {\r\n return 2\r\n}\r\n"
	write(p, before)
	git("add", "-A")
	git("commit", "-qm", "before")
	pinned := openFixture(t, root, "HEAD")
	write(p, after)
	git("add", "-A")
	git("commit", "-qm", "after")
	head := openFixture(t, root, "HEAD")
	write(p, "not committed\n")
	full := pinned.Read(context.Background(), ReadRequest{Path: p})
	if !full.Coverage.Complete || full.Text != before || full.Source.StartLine != 1 || full.Source.EndLine != 4 || full.Source.Revision != pinned.Snapshot().Revision {
		t.Fatalf("pinned raw read = %+v", full)
	}
	ranged := pinned.Read(context.Background(), ReadRequest{Path: p, StartLine: 3, EndLine: 3})
	sum := sha256.Sum256([]byte(" return 1\r\n"))
	if !ranged.Coverage.Complete || ranged.Text != " return 1\r\n" || ranged.Source.SHA256 != hex.EncodeToString(sum[:]) {
		t.Fatalf("exact range/hash = %+v", ranged)
	}
	found := pinned.Search(context.Background(), SearchRequest{Paths: []string{p}, Pattern: "return 1"})
	if !found.Coverage.Complete || len(found.Matches) != 1 || found.Matches[0].Source.SHA256 != ranged.Source.SHA256 {
		t.Fatalf("search citation cannot be recovered: %+v", found)
	}
	compared := head.Compare(context.Background(), pinned.Snapshot().Revision, []string{p})
	if !compared.Coverage.Complete || len(compared.Files) != 1 || len(compared.Files[0].Symbols) != 1 {
		t.Fatalf("comparison = %+v", compared)
	}
	symbol := compared.Files[0].Symbols[0].After
	recovered := head.Read(context.Background(), ReadRequest{Path: symbol.Source.Path, StartLine: symbol.Source.StartLine, EndLine: symbol.Source.EndLine})
	if !recovered.Coverage.Complete || recovered.Text != symbol.Text || recovered.Source.SHA256 != symbol.Source.SHA256 {
		t.Fatalf("comparison citation cannot be recovered: %+v", recovered)
	}
}

func TestReadEmptyUnterminatedInvalidAndUnsupportedRanges(t *testing.T) {
	root, git, write := fixture(t)
	write("plain.txt", "first\nlast")
	write("empty.txt", "")
	write("binary.dat", "a\x00b")
	write("pointer.txt", "version https://git-lfs.github.com/spec/v1\r\noid sha256:abcd\r\nsize 1\r\n")
	git("add", "-A")
	git("commit", "-qm", "raw cases")
	git("update-index", "--add", "--cacheinfo", "160000,"+git("rev-parse", "HEAD")+",submodule")
	if runtime.GOOS != "windows" {
		if err := os.Symlink("plain.txt", filepath.Join(root, "link.txt")); err != nil {
			t.Fatal(err)
		}
		git("add", "--", "link.txt")
	}
	git("commit", "-qm", "non-files")
	r := openFixture(t, root, "HEAD")
	for _, tc := range []struct {
		req        ReadRequest
		text       string
		start, end int
	}{
		{ReadRequest{Path: "plain.txt"}, "first\nlast", 1, 2},
		{ReadRequest{Path: "plain.txt", StartLine: 2}, "last", 2, 2},
		{ReadRequest{Path: "plain.txt", EndLine: 1}, "first\n", 1, 1},
		{ReadRequest{Path: "empty.txt"}, "", 0, 0},
	} {
		got := r.Read(context.Background(), tc.req)
		sum := sha256.Sum256([]byte(tc.text))
		if !got.Coverage.Complete || got.Text != tc.text || got.Source.StartLine != tc.start || got.Source.EndLine != tc.end || got.Source.SHA256 != hex.EncodeToString(sum[:]) {
			t.Fatalf("read %#v = %+v", tc.req, got)
		}
	}
	for _, req := range []ReadRequest{
		{Path: "plain.txt", StartLine: -1}, {Path: "plain.txt", StartLine: 2, EndLine: 1},
		{Path: "plain.txt", EndLine: 3}, {Path: "plain.txt", StartLine: 3}, {Path: "empty.txt", StartLine: 1, EndLine: 1},
	} {
		got := r.Read(context.Background(), req)
		if got.Coverage.Complete || got.Coverage.Reason != "invalid_request" || got.Text != "" || got.Source.SHA256 != "" {
			t.Fatalf("invalid read %#v = %+v", req, got)
		}
	}
	unsupported := []string{"binary.dat", "pointer.txt", "submodule"}
	if runtime.GOOS != "windows" {
		unsupported = append(unsupported, "link.txt")
	}
	for _, p := range unsupported {
		got := r.Read(context.Background(), ReadRequest{Path: p})
		if got.Coverage.Complete || got.Coverage.Reason != "unsupported" || got.Text != "" {
			t.Fatalf("non-source read %q = %+v", p, got)
		}
	}
	missing := r.Read(context.Background(), ReadRequest{Path: "untracked.txt"})
	if missing.Coverage.Complete || missing.Coverage.Reason != "untracked_or_absent" {
		t.Fatalf("missing read = %+v", missing)
	}
}
