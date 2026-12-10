package query

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPeekRejectsNonRegularFile(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "directory"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := PeekLines(root, "directory", 1, 2); err == nil {
		t.Fatal("peek accepted a directory")
	}
}
