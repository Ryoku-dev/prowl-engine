package knowledge

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestProposalFailureCleansPartialDirectory(t *testing.T) {
	for _, stage := range []string{"before-candidate", "before-metadata", "after-metadata"} {
		t.Run(stage, func(t *testing.T) {
			root := t.TempDir()
			repo := NewRepository(filepath.Join(root, "bundle"), atomicTestCodec{})
			if err := repo.Init(); err != nil {
				t.Fatal(err)
			}
			inbox := NewReviewInbox(filepath.Join(root, "inbox"), repo)
			injected := errors.New("injected write failure")
			inbox.proposalWriteStage = func(s string) error {
				if s == stage {
					return injected
				}
				return nil
			}
			candidate := []byte("---\ntype: Note\ntitle: Note\n---\nBody\n")
			if _, _, err := inbox.ProposeData(candidate, "note.md", "tester", nil, nil, time.Now()); !errors.Is(err, injected) {
				t.Fatalf("error = %v", err)
			}
			entries, err := os.ReadDir(inbox.Root)
			if err != nil || len(entries) != 0 {
				t.Fatalf("partial proposal remains: %v, %v", entries, err)
			}
			inbox.proposalWriteStage = nil
			if _, _, err := inbox.ProposeData(candidate, "note.md", "tester", nil, nil, time.Now()); err != nil {
				t.Fatalf("subsequent proposal failed: %v", err)
			}
			proposals, err := inbox.List()
			if err != nil || len(proposals) != 1 {
				t.Fatalf("inbox unusable: %+v, %v", proposals, err)
			}
		})
	}
}
