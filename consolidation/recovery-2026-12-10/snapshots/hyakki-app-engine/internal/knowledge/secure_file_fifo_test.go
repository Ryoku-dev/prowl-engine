//go:build linux || darwin || freebsd || openbsd || netbsd || dragonfly

package knowledge

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestRootedKnowledgeReadRejectsFIFOWithoutBlocking(t *testing.T) {
	if dir := os.Getenv("HYAKKI_TEST_KNOWLEDGE_FIFO"); dir != "" {
		root, err := os.OpenRoot(dir)
		if err != nil {
			t.Fatal(err)
		}
		defer root.Close()
		if _, err := readFileInRoot(root, "candidate.md", MaxDocumentBytes); err == nil {
			t.Fatal("FIFO accepted as knowledge")
		}
		return
	}
	dir := t.TempDir()
	if err := unix.Mkfifo(filepath.Join(dir, "candidate.md"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestRootedKnowledgeReadRejectsFIFOWithoutBlocking$")
	cmd.Env = append(os.Environ(), "HYAKKI_TEST_KNOWLEDGE_FIFO="+dir)
	output, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		t.Fatal("rooted knowledge read blocked on FIFO")
	}
	if err != nil {
		t.Fatalf("FIFO rejection failed: %s: %v", output, err)
	}
}
