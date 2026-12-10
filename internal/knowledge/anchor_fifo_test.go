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

func TestPinnedAnchorRejectsFIFOEvidenceWithoutBlocking(t *testing.T) {
	if dir := os.Getenv("HYAKKI_TEST_ANCHOR_FIFO"); dir != "" {
		root, err := os.OpenRoot(dir)
		if err != nil {
			t.Fatal(err)
		}
		defer root.Close()
		anchor := Anchor{Path: "evidence", LineStart: 1, LineEnd: 1}
		if got := CheckAnchorRoot(root, anchor); got.Status != AnchorInvalid {
			t.Fatalf("FIFO status = %s", got.Status)
		}
		doc := &Document{Prowl: Metadata{Anchors: []Anchor{anchor}}}
		FillMissingAnchorHashesRoot(doc, root, nil)
		if doc.Prowl.Anchors[0].ContentHash != "" {
			t.Fatal("FIFO evidence was hashed")
		}
		if _, err := snapshotBundleFilesRoot(NewRepository(dir, nil), root, "evidence"); err == nil {
			t.Fatal("FIFO canonical snapshot was accepted")
		}
		return
	}
	dir := t.TempDir()
	if err := unix.Mkfifo(filepath.Join(dir, "evidence"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestPinnedAnchorRejectsFIFOEvidenceWithoutBlocking$")
	cmd.Env = append(os.Environ(), "HYAKKI_TEST_ANCHOR_FIFO="+dir)
	output, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		t.Fatal("anchor evidence read blocked on FIFO")
	}
	if err != nil {
		t.Fatalf("FIFO evidence rejection failed: %s: %v", output, err)
	}
}
