package review

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestCaptureRejectsWorkspaceReplacedAfterIndexing(t *testing.T) {
	parent := t.TempDir()
	path := filepath.Join(parent, "workspace")
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	identity, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path, path+"-original"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	state := &captureState{ctx: context.Background(), c: &Capturer{Root: path, ExpectedRoot: identity}}
	if _, err := state.captureWorkspace(); !errors.Is(err, ErrConcurrentModification) {
		t.Fatalf("replaced workspace accepted: %v", err)
	}
}
