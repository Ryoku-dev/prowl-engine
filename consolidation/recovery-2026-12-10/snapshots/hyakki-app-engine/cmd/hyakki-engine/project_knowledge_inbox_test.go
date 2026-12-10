package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/neur0map/prowl/internal/application"
	"github.com/neur0map/prowl/internal/knowledge"
	"github.com/neur0map/prowl/internal/knowledge/okfv01"
	"github.com/neur0map/prowl/internal/workspace"
)

func TestPinnedProjectProposalReadSurvivesRootReplacement(t *testing.T) {
	root := t.TempDir()
	local := filepath.Join(root, ".prowl")
	repo := knowledge.NewRepository(filepath.Join(local, "knowledge"), okfv01.Codec{})
	if err := repo.Init(); err != nil {
		t.Fatal(err)
	}
	candidate := filepath.Join(t.TempDir(), "candidate.md")
	if err := os.WriteFile(candidate, []byte("---\ntype: Note\ntitle: Original\n---\nBody.\n"), 0600); err != nil {
		t.Fatal(err)
	}
	hostInbox := knowledge.NewReviewInbox(filepath.Join(local, "proposals"), repo)
	proposal, _, err := hostInbox.Propose(candidate, "note.md", "test", root, nil, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	project := &application.Project{Workspace: &workspace.Workspace{Root: root}}
	pinned, closePinned, err := pinnedProjectKnowledgeInbox(project, repo)
	if err != nil {
		t.Fatal(err)
	}
	defer closePinned()
	if err := os.Rename(local, local+"-original"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), local); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	got, err := pinned.Describe(proposal.ID)
	if err != nil || got.Proposal.ID != proposal.ID {
		t.Fatalf("pinned proposal: %+v %v", got, err)
	}
	if _, _, err := pinnedProjectKnowledgeInbox(project, repo); err == nil {
		t.Fatal("replacement escaped selected workspace")
	}
}

func TestHostDecidesProjectLocalProposal(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("project directory locks unavailable")
	}
	root, state := t.TempDir(), t.TempDir()
	repo := knowledge.NewRepository(filepath.Join(root, ".prowl", "knowledge"), okfv01.Codec{})
	if err := repo.Init(); err != nil {
		t.Fatal(err)
	}
	candidate := filepath.Join(t.TempDir(), "draft.md")
	if err := os.WriteFile(candidate, []byte("---\ntype: Note\ntitle: Project decision\n---\nBody.\n"), 0600); err != nil {
		t.Fatal(err)
	}
	inbox := knowledge.NewReviewInbox(filepath.Join(root, ".prowl", "proposals"), repo)
	proposal, _, err := inbox.Propose(candidate, "note.md", "test", root, nil, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	worker := newWorker()
	defer worker.close()
	id := "external:0:" + proposal.ID
	shown, err := worker.query(context.Background(), request{Root: root, State: state, Operation: "knowledge-proposal-show", Query: id})
	if err != nil {
		t.Fatal(err)
	}
	var description struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(shown.Result, &description); err != nil {
		t.Fatal(err)
	}
	decision := &decisionInput{ID: id, Action: "accept", Version: strings.Repeat("0", 64), IdempotencyKey: "host-test"}
	if _, err := worker.query(context.Background(), request{Root: root, State: state, Operation: "knowledge-decide", Decision: decision}); err == nil {
		t.Fatal("stale version accepted")
	}
	decision.Version = description.Version
	result, err := worker.query(context.Background(), request{Root: root, State: state, Operation: "knowledge-decide", Decision: decision})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(result.Result, []byte(id)) {
		t.Fatalf("missing qualified id: %s", result.Result)
	}
	replay, err := worker.query(context.Background(), request{Root: root, State: state, Operation: "knowledge-decide", Decision: decision})
	if err != nil || !bytes.Contains(replay.Result, []byte(`"idempotent":true`)) {
		t.Fatalf("replay %s %v", replay.Result, err)
	}
	if _, err := os.Stat(filepath.Join(root, ".prowl", "knowledge", "note.md")); err != nil {
		t.Fatal(err)
	}
}
