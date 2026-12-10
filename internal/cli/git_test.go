package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/neur0map/prowl/internal/application"
	"github.com/neur0map/prowl/internal/gitstate"
	"github.com/spf13/cobra"
	toon "github.com/toon-format/toon-go"
)

func controlGit(t *testing.T, root string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "core.hooksPath=" + os.DevNull, "-c", "core.fsmonitor=false", "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid"}, args...)...)
	cmd.Dir = root
	for _, v := range os.Environ() {
		if !strings.HasPrefix(v, "GIT_") {
			cmd.Env = append(cmd.Env, v)
		}
	}
	cmd.Env = append(cmd.Env, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
}
func controlWrite(t *testing.T, root, name, body string) {
	t.Helper()
	full := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(full), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
}
func controlExecute(t *testing.T, dir string, args ...string) ([]byte, error) {
	t.Helper()
	root := &cobra.Command{Use: "prowl"}
	Register(root, "test", "")
	var out, stderr bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&stderr)
	root.SetContext(application.WithRoot(context.Background(), dir))
	root.SetArgs(args)
	err := root.Execute()
	return out.Bytes(), err
}
func TestGitControlWorksWithoutIndexAndHonorsEmbeddedRoot(t *testing.T) {
	root := t.TempDir()
	controlGit(t, root, "init", "-b", "main")
	controlWrite(t, root, "task.go", "task\n")
	controlWrite(t, root, "foreign.go", "foreign\n")
	controlGit(t, root, "add", "task.go", "foreign.go")
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := controlExecute(t, root, "git", "status", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var state gitstate.Snapshot
	if err := json.Unmarshal(raw, &state); err != nil {
		t.Fatal(err)
	}
	if state.Root != root || state.Counts.Staged != 2 {
		t.Fatalf("wrong repository inspected: %s", raw)
	}
	blocked, err := controlExecute(t, root, "git", "preflight", "--action", "commit", "--expect", state.CandidateID, "--owned", "task.go", "--json")
	var result gitstate.Preflight
	if json.Unmarshal(blocked, &result) != nil || err == nil || result.OK || len(result.Blockers) == 0 {
		t.Fatalf("foreign staged path did not fail with structured evidence: %s %v", blocked, err)
	}
	approved, err := controlExecute(t, root, "git", "preflight", "--action", "commit", "--expect", state.CandidateID, "--owned", "task.go", "--owned", "foreign.go", "--json")
	if err != nil || json.Unmarshal(approved, &result) != nil || !result.OK {
		t.Fatalf("explicit complete scope failed: %s %v", approved, err)
	}
	if now, _ := os.Getwd(); now != cwd {
		t.Fatal("Git inspection changed process cwd")
	}
	if _, err := os.Stat(filepath.Join(root, ".prowl")); !os.IsNotExist(err) {
		t.Fatalf("read-only Git control initialized Prowl: %v", err)
	}
}
func TestGitStatusWireBudgetAndPaginationKeepFullScope(t *testing.T) {
	root := t.TempDir()
	controlGit(t, root, "init", "-b", "main")
	for i := 0; i < 12; i++ {
		controlWrite(t, root, fmt.Sprintf("path-%02d.go", i), "untracked\n")
	}
	raw, err := controlExecute(t, root, "git", "status", "--json", "--limit", "3", "--response-bytes", "2500")
	if err != nil {
		t.Fatal(err)
	}
	var page gitstate.Snapshot
	if err := json.Unmarshal(raw, &page); err != nil {
		t.Fatal(err)
	}
	if len(raw) > 2500 || page.Counts.Untracked != 12 || len(page.Paths) == 0 || page.Remaining == 0 || page.NextAfter == "" {
		t.Fatalf("bounded page hid scope or lost progress: %s", raw)
	}
	next, err := controlExecute(t, root, "git", "status", "--json", "--limit", "3", "--after", page.NextAfter)
	if err != nil {
		t.Fatal(err)
	}
	var more gitstate.Snapshot
	if json.Unmarshal(next, &more) != nil || len(more.Paths) == 0 || more.Paths[0].Path <= page.NextAfter || more.CandidateID != page.CandidateID {
		t.Fatalf("page recovery changed identity: %s", next)
	}
	if _, err := controlExecute(t, root, "git", "status", "--json", "--response-bytes", "1"); err == nil {
		t.Fatal("impossible complete response budget accepted")
	}
}
func TestChangedPathsAreLiteralNestedAndSanitized(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fsmonitor fixture")
	}
	root := t.TempDir()
	controlGit(t, root, "init", "-b", "main")
	controlWrite(t, root, "app/base.go", "base\n")
	controlWrite(t, root, "sibling.go", "base\n")
	controlGit(t, root, "add", ".")
	controlGit(t, root, "commit", "-m", "base")
	controlWrite(t, root, "app/base.go", "updated\n")
	controlWrite(t, root, "app/space tab\tnewline\n.go", "new\n")
	controlWrite(t, root, "sibling.go", "foreign\n")
	foreign := t.TempDir()
	controlGit(t, foreign, "init")
	script := filepath.Join(t.TempDir(), "monitor")
	sentinel := filepath.Join(root, "executed")
	if err := os.WriteFile(script, []byte("#!/bin/sh\ntouch '"+sentinel+"'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	controlGit(t, root, "config", "core.fsmonitor", script)
	t.Setenv("GIT_DIR", filepath.Join(foreign, ".git"))
	t.Setenv("GIT_WORK_TREE", foreign)
	t.Setenv("GIT_INDEX_FILE", filepath.Join(foreign, ".git", "index"))
	paths, err := changedFiles(context.Background(), filepath.Join(root, "app"), "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) != 2 || paths[0] != "base.go" || paths[1] != "space tab\tnewline\n.go" {
		t.Fatalf("literal nested paths lost: %q", paths)
	}
	if _, err := os.Stat(sentinel); !os.IsNotExist(err) {
		t.Fatalf("read command executed repository configuration: %v", err)
	}
	if _, err := changedFiles(context.Background(), root, "--output=written"); err == nil {
		t.Fatal("option-like base accepted")
	}
}

func TestGitAgentDefaultTOONRoundTripsCandidateIntoPreflight(t *testing.T) {
	root := t.TempDir()
	controlGit(t, root, "init", "-b", "main")
	controlWrite(t, root, "task.go", "task\n")
	controlGit(t, root, "add", "task.go")
	raw, err := controlExecute(t, root, "git", "status", "--response-bytes", "2500")
	if err != nil {
		t.Fatal(err)
	}
	decoded, decodeErr := toon.Decode(raw)
	data, marshalErr := json.Marshal(decoded)
	var state gitstate.Snapshot
	parseErr := json.Unmarshal(data, &state)
	if len(raw) > 2500 || json.Valid(raw) || decodeErr != nil || marshalErr != nil || parseErr != nil || state.CandidateID == "" || state.Counts.Staged != 1 {
		t.Fatalf("agent default is not recoverable bounded TOON: %s", raw)
	}
	checked, err := controlExecute(t, root, "git", "preflight", "--action", "commit", "--expect", state.CandidateID, "--owned", "task.go")
	decoded, decodeErr = toon.Decode(checked)
	data, marshalErr = json.Marshal(decoded)
	var preflight gitstate.Preflight
	parseErr = json.Unmarshal(data, &preflight)
	if err != nil || decodeErr != nil || marshalErr != nil || parseErr != nil || !preflight.OK {
		t.Fatalf("TOON candidate cannot be used by the host: %s %v", checked, err)
	}
}
