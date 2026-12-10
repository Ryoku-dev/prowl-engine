package knowledge

import (
	"path/filepath"
	"testing"
	"time"
)

func TestProposalRejectsReservedKnowledgeTargets(t *testing.T) {
	parent := t.TempDir()
	repo := NewRepository(filepath.Join(parent, "bundle"), atomicTestCodec{})
	if err := repo.Init(); err != nil {
		t.Fatal(err)
	}
	inbox := NewReviewInbox(filepath.Join(parent, "inbox"), repo)
	for _, target := range []string{"index.md", "log.md", "INDEX.MD", "nested/Log.md"} {
		_, _, err := inbox.ProposeData([]byte("---\ntype: Note\ntitle: Note\n---\nBody\n"), target, "test", nil, nil, time.Now())
		if err == nil {
			t.Errorf("reserved target %q accepted", target)
		}
	}
}
