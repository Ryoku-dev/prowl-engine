package knowledge

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProjectProposalListBoundsAndCancellation(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"a", "b", "c"} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	inbox := &ReviewInbox{pinnedRoot: root}
	if _, err := inbox.listProjectContext(context.Background(), 2); err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("unbounded entries accepted: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := inbox.listProjectContext(ctx, 5); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled list: %v", err)
	}
}
