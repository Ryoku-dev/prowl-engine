package knowledge

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

type pinnedProcessOutput struct {
	ID, Version, Status string
	Idempotent          bool
}

func TestPinnedProposalAcrossProcesses(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("pinned directory locking is unavailable")
	}
	root := t.TempDir()
	for _, dir := range []string{".prowl/knowledge", ".prowl/proposals"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0700); err != nil {
			t.Fatal(err)
		}
	}
	run := func(mode string, args ...string) pinnedProcessOutput {
		t.Helper()
		cmd := exec.Command(os.Args[0], "-test.run=^TestPinnedProcessHelper$")
		cmd.Env = append(os.Environ(), "HYAKKI_PINNED_PROCESS_MODE="+mode, "HYAKKI_PINNED_PROCESS_ROOT="+root, "HYAKKI_PINNED_PROCESS_ARGS="+encodePinnedArgs(args))
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %s: %v", mode, out, err)
		}
		var value pinnedProcessOutput
		if err := json.Unmarshal(out, &value); err != nil {
			t.Fatalf("%s: %s: %v", mode, out, err)
		}
		return value
	}
	proposed := run("propose")
	if proposed.ID == "" || proposed.Version == "" {
		t.Fatalf("proposal=%+v", proposed)
	}
	described := run("describe", proposed.ID)
	if described.ID != proposed.ID || described.Version != proposed.Version {
		t.Fatalf("describe=%+v", described)
	}
	accepted := run("accept", proposed.ID, proposed.Version)
	if accepted.Status != "accepted" || accepted.Idempotent {
		t.Fatalf("accepted=%+v", accepted)
	}
	replay := run("accept", proposed.ID, proposed.Version)
	if replay.Status != "accepted" || !replay.Idempotent {
		t.Fatalf("replay=%+v", replay)
	}
	if _, err := os.Stat(filepath.Join(root, ".prowl/knowledge/note.md")); err != nil {
		t.Fatal(err)
	}
}

func encodePinnedArgs(args []string) string { data, _ := json.Marshal(args); return string(data) }

func TestPinnedProcessHelper(t *testing.T) {
	mode := os.Getenv("HYAKKI_PINNED_PROCESS_MODE")
	if mode == "" {
		return
	}
	root := os.Getenv("HYAKKI_PINNED_PROCESS_ROOT")
	var args []string
	if err := json.Unmarshal([]byte(os.Getenv("HYAKKI_PINNED_PROCESS_ARGS")), &args); err != nil {
		t.Fatal(err)
	}
	domain, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer domain.Close()
	bundle, err := domain.OpenRoot(".prowl/knowledge")
	if err != nil {
		t.Fatal(err)
	}
	defer bundle.Close()
	inboxRoot, err := domain.OpenRoot(".prowl/proposals")
	if err != nil {
		t.Fatal(err)
	}
	defer inboxRoot.Close()
	inbox := NewPinnedReviewInbox(inboxRoot, NewPinnedRepository(bundle, atomicTestCodec{}), domain)
	var out pinnedProcessOutput
	switch mode {
	case "propose":
		proposal, _, err := inbox.ProposeData([]byte("---\ntype: Note\ntitle: Candidate\n---\nBody.\n"), "note.md", "tester", domain, nil, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		state, err := inbox.Describe(proposal.ID)
		if err != nil {
			t.Fatal(err)
		}
		out = pinnedProcessOutput{ID: proposal.ID, Version: state.Version}
	case "describe":
		state, err := inbox.Describe(args[0])
		if err != nil {
			t.Fatal(err)
		}
		out = pinnedProcessOutput{ID: state.Proposal.ID, Version: state.Version}
	case "accept":
		result, err := inbox.Decide(context.Background(), DecisionRequest{ProposalID: args[0], Action: DecisionAccept, ExpectedVersion: args[1], IdempotencyKey: "once", PrincipalID: LocalPrincipalID}, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		out = pinnedProcessOutput{Status: result.Proposal.Status, Idempotent: result.Idempotent}
	default:
		t.Fatal("unknown mode")
	}
	bytes, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Print(string(bytes))
	os.Exit(0)
}
