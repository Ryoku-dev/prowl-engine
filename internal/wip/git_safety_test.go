package wip

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestInvestigateRefusesEnvironmentRedirectionAndFSMonitor(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fsmonitor fixture")
	}
	root := t.TempDir()
	foreign := t.TempDir()
	git(t, root, "init")
	git(t, foreign, "init")
	write(t, root, "task.go", "// TODO: task\n")
	git(t, root, "add", "task.go")
	write(t, foreign, "not-ours.go", "// FIXME: foreign\n")
	git(t, foreign, "add", "not-ours.go")
	script := filepath.Join(t.TempDir(), "monitor")
	sentinel := filepath.Join(root, "executed")
	if err := os.WriteFile(script, []byte("#!/bin/sh\ntouch '"+sentinel+"'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	git(t, root, "config", "core.fsmonitor", script)
	t.Setenv("GIT_DIR", filepath.Join(foreign, ".git"))
	t.Setenv("GIT_WORK_TREE", foreign)
	t.Setenv("GIT_INDEX_FILE", filepath.Join(foreign, ".git", "index"))
	report, err := Investigate(context.Background(), root, nil, nil, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Files) != 1 || report.Files[0].Path != "task.go" || report.Files[0].Status != "staged" {
		t.Fatalf("working-set evidence redirected: %+v", report)
	}
	if _, err := os.Stat(sentinel); !os.IsNotExist(err) {
		t.Fatalf("fsmonitor executed: %v", err)
	}
}
