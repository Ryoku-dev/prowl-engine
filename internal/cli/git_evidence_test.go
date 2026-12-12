package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/neur0map/prowl/internal/gitevidence"
)

func TestGitEvidenceCLIRecoversPinnedCitationsWithoutSourceStartup(t *testing.T) {
	isolateCLIBrain(t)
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	root := t.TempDir()
	controlGit(t, root, "init", "-b", "main")
	controlWrite(t, root, "scope,one.go", "package p\nfunc Target() int { return 1 }\n")
	controlWrite(t, root, "scope,two.go", "package p\nfunc Other() int { return 1 }\n")
	controlWrite(t, root, "excluded.go", "package p\nfunc Excluded() int { return 1 }\n")
	controlGit(t, root, "add", "-A")
	controlGit(t, root, "commit", "-m", "first")
	raw, err := controlExecute(t, root, "git", "inspect", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var inspection gitevidence.Inspection
	if err := json.Unmarshal(raw, &inspection); err != nil {
		t.Fatal(err)
	}
	if !inspection.Coverage.Complete || len(inspection.Branches) != 1 || inspection.Snapshot.Revision == "" || len(inspection.Worktrees) != 1 || inspection.Worktrees[0].Path != root {
		t.Fatalf("inspection: %s", raw)
	}
	first := inspection.Snapshot.Revision
	controlWrite(t, root, "scope,one.go", "package p\nfunc Target() int { return 2 }\n")
	controlGit(t, root, "add", "--", "scope,one.go")
	controlGit(t, root, "commit", "-m", "second")
	controlWrite(t, root, "scope,one.go", "package p\nfunc Target() int { return 99 }\n")

	raw, err = controlExecute(t, root, "git", "search", "--ref", first, "--path", "scope,one.go", "--path", "scope,two.go", "--pattern", "return 1", "--json")
	var search gitevidence.SearchResult
	if err != nil || json.Unmarshal(raw, &search) != nil || !search.Coverage.Complete || len(search.Matches) != 2 || search.Snapshot.Revision != first {
		t.Fatalf("pinned literal scopes: %s, %v", raw, err)
	}
	for _, match := range search.Matches {
		if match.Source.Path == "excluded.go" {
			t.Fatalf("path scope escaped: %+v", match)
		}
		raw, err = controlExecute(t, root, "git", "read", "--ref", first, "--path", match.Source.Path, "--start-line", "2", "--end-line", "2", "--json")
		var read gitevidence.ReadResult
		if err != nil || json.Unmarshal(raw, &read) != nil || !read.Coverage.Complete || read.Source.SHA256 != match.Source.SHA256 {
			t.Fatalf("citation recovery: %s, %v", raw, err)
		}
	}
	raw, err = controlExecute(t, root, "git", "history", "--path", "scope,one.go", "--pattern", "return 2", "--json")
	var history gitevidence.HistoryResult
	if err != nil || json.Unmarshal(raw, &history) != nil || !history.Coverage.Complete || len(history.Commits) != 1 || history.Commits[0].Subject != "second" {
		t.Fatalf("pickaxe: %s, %v", raw, err)
	}
	raw, err = controlExecute(t, root, "git", "blame", "--ref", first, "--path", "scope,one.go", "--symbol", "Target", "--json")
	var blame gitevidence.BlameResult
	if err != nil || json.Unmarshal(raw, &blame) != nil || !blame.Coverage.Complete || len(blame.Lines) != 1 || blame.Lines[0].Revision != first || blame.Lines[0].Text != "func Target() int { return 1 }" {
		t.Fatalf("committed provenance: %s, %v", raw, err)
	}
	raw, err = controlExecute(t, root, "git", "compare", "--base", first, "--path", "scope,one.go", "--json")
	var comparison gitevidence.Comparison
	if err != nil || json.Unmarshal(raw, &comparison) != nil || !comparison.Coverage.Complete || len(comparison.Files) != 1 || len(comparison.Files[0].Symbols) != 1 || comparison.Files[0].Symbols[0].After == nil || comparison.Files[0].Symbols[0].After.Text != "func Target() int { return 2 }\n" {
		t.Fatalf("committed comparison: %s, %v", raw, err)
	}
	if _, err := os.Stat(filepath.Join(root, ".prowl")); !os.IsNotExist(err) {
		t.Fatalf("native Git initialized source state: %v", err)
	}
	if _, err := os.Stat(os.Getenv("PROWL_BRAIN_HOME")); !os.IsNotExist(err) {
		t.Fatalf("native Git initialized brain state: %v", err)
	}
}

func TestGitEvidenceCLIUnavailableAndLimitedCoverageRemainVisible(t *testing.T) {
	isolateCLIBrain(t)
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	root := t.TempDir()
	controlGit(t, root, "init", "-b", "main")
	controlWrite(t, root, "a.txt", "needle\nneedle\n")
	controlGit(t, root, "add", "-A")
	controlGit(t, root, "commit", "-m", "lines")
	raw, err := controlExecute(t, root, "git", "history", "--ref", "refs/heads/missing", "--json")
	var history gitevidence.HistoryResult
	if err != nil || json.Unmarshal(raw, &history) != nil || history.Coverage.Complete || history.Coverage.Reason != "unavailable" || history.Commits == nil {
		t.Fatalf("unavailable history looked complete: %s, %v", raw, err)
	}
	raw, err = controlExecute(t, root, "git", "search", "--pattern", "needle", "--limit", "1", "--json")
	var search gitevidence.SearchResult
	if err != nil || json.Unmarshal(raw, &search) != nil || search.Coverage.Complete || search.Coverage.Reason != "limit" || len(search.Matches) != 1 {
		t.Fatalf("limited search looked complete: %s, %v", raw, err)
	}
}
