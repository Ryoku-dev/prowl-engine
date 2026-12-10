package knowledge

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestPinnedProposalRecoveryAfterRootsReplaced(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("directory locks unsupported")
	}
	parent := t.TempDir()
	source := filepath.Join(parent, "source")
	bundle := filepath.Join(parent, "bundle")
	inboxPath := filepath.Join(parent, "inbox")
	for _, p := range []string{source, bundle, inboxPath} {
		if err := os.Mkdir(p, 0700); err != nil {
			t.Fatal(err)
		}
	}
	sourceRoot, err := os.OpenRoot(source)
	if err != nil {
		t.Fatal(err)
	}
	defer sourceRoot.Close()
	bundleRoot, err := os.OpenRoot(bundle)
	if err != nil {
		t.Fatal(err)
	}
	defer bundleRoot.Close()
	inboxRoot, err := os.OpenRoot(inboxPath)
	if err != nil {
		t.Fatal(err)
	}
	defer inboxRoot.Close()
	repo := NewPinnedRepository(bundleRoot, atomicTestCodec{})
	inbox := NewPinnedReviewInbox(inboxRoot, repo, sourceRoot)
	for _, p := range []string{source, bundle, inboxPath} {
		if err := os.Rename(p, p+"-old"); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(t.TempDir(), p); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
	}
	now := time.Date(2026, 7, 24, 12, 0, 0, 0, time.UTC)
	proposal, _, err := inbox.ProposeData([]byte("---\ntype: Note\ntitle: Candidate\n---\nBody.\n"), "candidate.md", "tester", sourceRoot, nil, now)
	if err != nil {
		t.Fatal(err)
	}
	list, err := inbox.List()
	if err != nil || len(list) != 1 {
		t.Fatalf("list=%+v err=%v", list, err)
	}
	state, err := inbox.Describe(proposal.ID)
	if err != nil {
		t.Fatal(err)
	}
	request := DecisionRequest{ProposalID: proposal.ID, Action: DecisionAccept, ExpectedVersion: state.Version, IdempotencyKey: "once", PrincipalID: LocalPrincipalID}
	inbox.afterCanonicalWrites = func() { panic("interruption") }
	func() {
		defer func() {
			if recover() != "interruption" {
				t.Fatal("expected interruption")
			}
		}()
		_, _ = inbox.Decide(context.Background(), request, now)
	}()
	inbox.afterCanonicalWrites = nil
	result, err := inbox.Decide(context.Background(), request, now)
	if err != nil || !result.Idempotent || result.Proposal.Status != "accepted" {
		t.Fatalf("recovery=%+v err=%v", result, err)
	}
	if _, err := os.Stat(filepath.Join(bundle+"-old", "candidate.md")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(bundle, "candidate.md")); !os.IsNotExist(err) {
		t.Fatalf("replacement written: %v", err)
	}
}

func TestHostDecisionRetainsRootsWhenPathsReplaced(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("host directory locks are not supported on Windows")
	}
	parent := t.TempDir()
	bundle := filepath.Join(parent, "bundle")
	inboxPath := filepath.Join(parent, "inbox")
	repo := NewRepository(bundle, atomicTestCodec{})
	if err := repo.Init(); err != nil {
		t.Fatal(err)
	}
	candidate := filepath.Join(parent, "candidate.md")
	if err := os.WriteFile(candidate, []byte("---\ntype: Note\ntitle: Note\n---\nBody.\n"), 0600); err != nil {
		t.Fatal(err)
	}
	inbox := NewReviewInbox(inboxPath, repo)
	now := time.Now()
	proposal, _, err := inbox.Propose(candidate, "note.md", "tester", "", nil, now)
	if err != nil {
		t.Fatal(err)
	}
	state, err := inbox.Describe(proposal.ID)
	if err != nil {
		t.Fatal(err)
	}
	inbox.afterCanonicalWrites = func() {
		for _, p := range []string{bundle, inboxPath} {
			if err := os.Rename(p, p+"-old"); err != nil {
				panic(err)
			}
			if err := os.Mkdir(p, 0700); err != nil {
				panic(err)
			}
		}
	}
	result, err := inbox.Decide(context.Background(), DecisionRequest{ProposalID: proposal.ID, Action: DecisionAccept, ExpectedVersion: state.Version, IdempotencyKey: "key", PrincipalID: LocalPrincipalID}, now)
	if err != nil || result.Proposal.Status != "accepted" {
		t.Fatalf("decision=%+v err=%v", result, err)
	}
	if _, err := os.Stat(filepath.Join(inboxPath, proposal.ID, "proposal.json")); !os.IsNotExist(err) {
		t.Fatalf("replacement inbox modified: %v", err)
	}
	if _, err := os.Stat(filepath.Join(bundle, "note.md")); !os.IsNotExist(err) {
		t.Fatalf("replacement bundle modified: %v", err)
	}
}

func TestProjectBindingRejectsReplacedKnowledgeDirectories(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("directory locks unsupported")
	}
	for _, changed := range []string{"bundle", "inbox"} {
		t.Run(changed, func(t *testing.T) {
			workspace := t.TempDir()
			for _, dir := range []string{"bundle", "inbox"} {
				if err := os.Mkdir(filepath.Join(workspace, dir), 0700); err != nil {
					t.Fatal(err)
				}
			}
			domain, err := os.OpenRoot(workspace)
			if err != nil {
				t.Fatal(err)
			}
			defer domain.Close()
			bundle, err := domain.OpenRoot("bundle")
			if err != nil {
				t.Fatal(err)
			}
			defer bundle.Close()
			inboxRoot, err := domain.OpenRoot("inbox")
			if err != nil {
				t.Fatal(err)
			}
			defer inboxRoot.Close()
			inbox, err := NewPinnedProjectReviewInbox(inboxRoot, NewPinnedRepository(bundle, atomicTestCodec{}), domain, "inbox", "bundle")
			if err != nil {
				t.Fatal(err)
			}
			dir := filepath.Join(workspace, changed)
			if err := os.Rename(dir, dir+"-old"); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(dir, 0700); err != nil {
				t.Fatal(err)
			}
			_, _, err = inbox.ProposeDataContext(context.Background(), []byte("---\ntype: Note\ntitle: Note\n---\nBody\n"), "note.md", "test", domain, nil, time.Now())
			if err == nil {
				t.Fatal("accepted replaced knowledge directory")
			}
			entries, readErr := os.ReadDir(filepath.Join(workspace, "inbox"))
			if readErr != nil || len(entries) != 0 {
				t.Fatalf("replacement modified: %v %v", entries, readErr)
			}
		})
	}
}

func TestProjectBindingDetectsReplacementDuringDecision(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("directory locks unsupported")
	}
	workspace := t.TempDir()
	for _, name := range []string{"bundle", "inbox"} {
		if err := os.Mkdir(filepath.Join(workspace, name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	domain, err := os.OpenRoot(workspace)
	if err != nil {
		t.Fatal(err)
	}
	defer domain.Close()
	bundle, err := domain.OpenRoot("bundle")
	if err != nil {
		t.Fatal(err)
	}
	defer bundle.Close()
	root, err := domain.OpenRoot("inbox")
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	inbox, err := NewPinnedProjectReviewInbox(root, NewPinnedRepository(bundle, atomicTestCodec{}), domain, "inbox", "bundle")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	proposal, _, err := inbox.ProposeDataContext(context.Background(), []byte("---\ntype: Note\ntitle: Note\n---\nBody\n"), "note.md", "tester", domain, nil, now)
	if err != nil {
		t.Fatal(err)
	}
	state, err := inbox.Describe(proposal.ID)
	if err != nil {
		t.Fatal(err)
	}
	inbox.afterCanonicalWrites = func() {
		dir := filepath.Join(workspace, "bundle")
		if err := os.Rename(dir, dir+"-old"); err != nil {
			panic(err)
		}
		if err := os.Mkdir(dir, 0700); err != nil {
			panic(err)
		}
	}
	result, err := inbox.Decide(context.Background(), DecisionRequest{ProposalID: proposal.ID, Action: DecisionAccept, ExpectedVersion: state.Version, IdempotencyKey: "key", PrincipalID: LocalPrincipalID}, now)
	if !errors.Is(err, ErrProjectBindingChanged) || result.Proposal.Status != "" {
		t.Fatalf("misreported decision %+v, %v", result, err)
	}
	if _, err := os.Stat(filepath.Join(workspace, "bundle", "note.md")); !os.IsNotExist(err) {
		t.Fatalf("replacement modified: %v", err)
	}
}

func TestProposalInspectionDoesNotCreateLockFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("directory locks unsupported")
	}
	workspace := t.TempDir()
	for _, dir := range []string{"bundle", "inbox"} {
		if err := os.Mkdir(filepath.Join(workspace, dir), 0700); err != nil {
			t.Fatal(err)
		}
	}
	domain, err := os.OpenRoot(workspace)
	if err != nil {
		t.Fatal(err)
	}
	defer domain.Close()
	bundle, err := domain.OpenRoot("bundle")
	if err != nil {
		t.Fatal(err)
	}
	defer bundle.Close()
	root, err := domain.OpenRoot("inbox")
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	inbox, err := NewPinnedProjectReviewInbox(root, NewPinnedRepository(bundle, atomicTestCodec{}), domain, "inbox", "bundle")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := inbox.ListContext(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(workspace, "inbox", ".decision.lock")); !os.IsNotExist(err) {
		t.Fatalf("inspection created lock file: %v", err)
	}
}
