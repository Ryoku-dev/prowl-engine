//go:build linux

package main

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestEphemeralGitOperations(t *testing.T) {
	root := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "HOME="+t.TempDir(), "GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.invalid", "GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.invalid")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s: %v", args, out, err)
		}
	}
	git("init", "-q")
	file := filepath.Join(root, "app.go")
	if err := os.WriteFile(file, []byte("package app\nfunc Before() {}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	git("add", "app.go")
	git("commit", "-qm", "initial")
	if err := os.WriteFile(file, []byte("package app\n// TODO resume\nfunc After() {}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	changed, err := runEphemeral(context.Background(), request{Root: root, Operation: "changed"})
	if err != nil {
		t.Fatal(err)
	}
	var paths struct {
		Files []struct {
			File string `json:"file"`
		} `json:"files"`
	}
	if err := json.Unmarshal(changed.Result, &paths); err != nil {
		t.Fatal(err)
	}
	if len(paths.Files) != 1 || paths.Files[0].File != "app.go" {
		t.Fatalf("changed: %s", changed.Result)
	}
	result, err := runEphemeral(context.Background(), request{Root: root, Operation: "wip"})
	if err != nil {
		t.Fatal(err)
	}
	var report struct {
		Files []struct {
			Path    string `json:"path"`
			Markers []struct {
				Kind string `json:"kind"`
			} `json:"markers"`
		} `json:"files"`
	}
	if err := json.Unmarshal(result.Result, &report); err != nil {
		t.Fatal(err)
	}
	if len(report.Files) != 1 || report.Files[0].Path != "app.go" || len(report.Files[0].Markers) != 1 || report.Files[0].Markers[0].Kind != "TODO" {
		t.Fatalf("wip: %s", result.Result)
	}
}
