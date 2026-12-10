package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/neur0map/prowl/internal/application"
	"github.com/neur0map/prowl/internal/brain"
	"github.com/neur0map/prowl/internal/learning"
	"github.com/neur0map/prowl/internal/workspace"
	"github.com/spf13/cobra"
)

func isolateCLIBrain(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PROWL_BRAIN_HOME", filepath.Join(home, "brain"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, "state"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	t.Setenv("PROWL_LEARNING", "1")
	t.Setenv("PROWL_SESSION_ID", "")
	t.Setenv("PROWL_CAPTURE_OUTPUT", "0")
}
func tinyBrainProject(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/brainfixture\n\ngo 1.26\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\nfunc main() {}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	return root
}
func executeBrainCLI(t *testing.T, root, input string, args ...string) ([]byte, error) {
	t.Helper()
	cmd := &cobra.Command{Use: "prowl", SilenceUsage: true, SilenceErrors: true}
	Register(cmd, "test", "")
	cmd.SetContext(application.WithRoot(context.Background(), root))
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetIn(strings.NewReader(input))
	cmd.SetArgs(append([]string{"--json"}, args...))
	err := cmd.Execute()
	return out.Bytes(), err
}
func mustBrainCLI(t *testing.T, root, input string, args ...string) []byte {
	t.Helper()
	out, err := executeBrainCLI(t, root, input, args...)
	if err != nil {
		t.Fatalf("%v: %v\n%s", args, err, out)
	}
	if !json.Valid(out) {
		t.Fatalf("incomplete JSON envelope for %v: %q", args, out)
	}
	return out
}
func putCLINote(t *testing.T, root, path, body string) string {
	t.Helper()
	out := mustBrainCLI(t, root, body, "brain", "note", "put", path, "--title", "Human note")
	var result struct {
		Ref string `json:"ref"`
	}
	if err := json.Unmarshal(out, &result); err != nil {
		t.Fatal(err)
	}
	if _, err := brain.ParseRef(result.Ref); err != nil {
		t.Fatal(err)
	}
	return result.Ref
}
func ingestCLIEvent(t *testing.T, root string, event learning.Event) learning.Result {
	t.Helper()
	raw, err := json.Marshal(event)
	if err != nil {
		t.Fatal(err)
	}
	out := mustBrainCLI(t, root, string(raw), "learn", "ingest")
	var results []learning.Result
	if err = json.Unmarshal(out, &results); err != nil {
		t.Fatal(err)
	}
	if len(results) != 1 {
		t.Fatalf("one event produced %d receipts", len(results))
	}
	return results[0]
}

func TestBrainCommandRecipesResolveBehaviorally(t *testing.T) {
	root := &cobra.Command{Use: "prowl"}
	Register(root, "test", "")
	recipes := [][]string{{"brain", "status"}, {"brain", "projects", "attach", "."}, {"brain", "recall", "needle", "--project", "p", "--worktree", "w", "--session", "s", "--response-bytes", "2048"}, {"brain", "show", "brain:v1/p/w/n", "--offset", "10", "--bytes", "100"}, {"brain", "maintain", "--max-events", "2"}, {"brain", "policy", "--memory-enabled=false"}, {"brain", "forget", "--all", "--all-sessions", "--yes"}, {"brain", "export", "dest", "--project", "p", "--all"}, {"brain", "vault", "preview", "dest", "--project", "p", "--worktree", "w"}, {"brain", "vault", "bind", "dest", "--project", "p", "--worktree", "w", "--yes"}, {"brain", "vault", "unbind", "--project", "p", "--worktree", "w", "--yes"}, {"brain", "relocate", "dest", "--project", "p", "--worktree", "w", "--yes"}, {"brain", "note", "put", "n.md", "--title", "note"}, {"brain", "feedback", "ref", "--outcome", "wrong"}, {"brain", "reenable", "ref", "--generation", "1", "--yes"}, {"learn", "ingest"}, {"learn", "status"}, {"learn", "recall"}, {"learn", "handoff"}, {"learn", "forget"}, {"learn", "consolidate"}}
	for _, recipe := range recipes {
		cmd, args, err := root.Find(recipe)
		if err != nil || cmd == root || cmd.RunE == nil {
			t.Fatalf("recipe %v did not resolve: %v", recipe, err)
		}
		if err = cmd.ParseFlags(args); err != nil {
			t.Fatalf("recipe %v flags: %v", recipe, err)
		}
	}
}

func TestBrainZeroInitBootAndUnattachedRootNeverOpenSource(t *testing.T) {
	isolateCLIBrain(t)
	root := tinyBrainProject(t)
	out := mustBrainCLI(t, root, "", "agent", "boot", "--response-bytes", "2048")
	if len(out) > 2048 {
		t.Fatalf("boot exceeds whole envelope: %d", len(out))
	}
	var boot agentBoot
	if err := json.Unmarshal(out, &boot); err != nil {
		t.Fatal(err)
	}
	if boot.IndexState == "unattached" {
		t.Fatal("recognized zero-init project was unattached")
	}
	ws, err := application.ResolveBrainWorkspace(application.WithRoot(context.Background(), root), ".")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{ws.DB, filepath.Join(root, ".prowl")} {
		if _, err = os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("cheap boot created source state %s: %v", path, err)
		}
	}
	unknown := t.TempDir()
	out = mustBrainCLI(t, unknown, "", "agent", "boot")
	if err = json.Unmarshal(out, &boot); err != nil {
		t.Fatal(err)
	}
	if boot.IndexState != "unattached" || !strings.Contains(boot.Recovery, "attach") {
		t.Fatalf("unknown cwd not explicit: %s", out)
	}
	mustBrainCLI(t, unknown, "", "brain", "projects", "attach", ".")
	out = mustBrainCLI(t, unknown, "", "brain", "status")
	if strings.Contains(string(out), "\"attached\": false") {
		t.Fatalf("WithRoot attach did not attach requested folder: %s", out)
	}
	projects, err := workspace.ProjectsContext(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, p := range projects {
		if p.Root == unknown {
			found = true
		}
	}
	if !found {
		t.Fatal("attach used process cwd instead of request root")
	}
}

func TestBrainScopeBeforeRankingAndQualifiedRecoveryOutsideCheckout(t *testing.T) {
	isolateCLIBrain(t)
	one, two := tinyBrainProject(t), tinyBrainProject(t)
	own := putCLINote(t, one, "own.md", "scopequery local answer")
	foreign := putCLINote(t, two, "foreign.md", strings.Repeat("scopequery ", 200)+"foreign private detail")
	var recall brainRecallView
	out := mustBrainCLI(t, one, "", "brain", "recall", "scopequery", "--limit", "1")
	if err := json.Unmarshal(out, &recall); err != nil {
		t.Fatal(err)
	}
	if len(recall.Records) != 1 || recall.Records[0].Ref != own || strings.Contains(string(out), foreign) {
		t.Fatalf("foreign rank crowded current owner: %s", out)
	}
	out = mustBrainCLI(t, t.TempDir(), "", "brain", "show", own, "--response-bytes", "2048")
	if !strings.Contains(string(out), "local answer") {
		t.Fatalf("qualified non-session recovery depended on checkout: %s", out)
	}
	ws, err := application.ResolveBrainWorkspace(application.WithRoot(context.Background(), two), ".")
	if err != nil {
		t.Fatal(err)
	}
	out = mustBrainCLI(t, one, "", "brain", "recall", "scopequery", "--project", ws.ProjectID, "--worktree", ws.WorktreeID)
	if err = json.Unmarshal(out, &recall); err != nil {
		t.Fatal(err)
	}
	if len(recall.Records) != 1 || recall.Records[0].Ref != foreign {
		t.Fatalf("explicit foreign selection failed: %s", out)
	}
}

func TestBrainCompleteBudgetsUTF8HashAndDurableHumanEdits(t *testing.T) {
	isolateCLIBrain(t)
	root := tinyBrainProject(t)
	ref := putCLINote(t, root, "durable/recipe.md", strings.Repeat("恢复🚀 memory paragraph\n", 300))
	for _, budget := range []int{2048, 8192} {
		out := mustBrainCLI(t, root, "", "brain", "recall", "memory", "--response-bytes", fmt.Sprint(budget))
		if len(out) > budget {
			t.Fatalf("whole recall envelope %d > %d", len(out), budget)
		}
		var view brainRecallView
		if err := json.Unmarshal(out, &view); err != nil {
			t.Fatal(err)
		}
		if len(view.Records) == 0 && (view.Omitted == 0 || !strings.Contains(view.Recovery, ref)) {
			t.Fatalf("silent omission: %s", out)
		}
	}
	var recovered []byte
	offset := 0
	var fullHash string
	for step := range 64 {
		out := mustBrainCLI(t, t.TempDir(), "", "brain", "show", ref, "--offset", fmt.Sprint(offset), "--bytes", "8192", "--response-bytes", "2048")
		if len(out) > 2048 {
			t.Fatalf("show envelope exceeded budget: %d", len(out))
		}
		var page struct {
			Content      string `json:"content"`
			Hash         string `json:"hash"`
			NextOffset   int    `json:"next_offset"`
			OmittedAfter int    `json:"omitted_after"`
		}
		if err := json.Unmarshal(out, &page); err != nil {
			t.Fatal(err)
		}
		if !utf8.ValidString(page.Content) {
			t.Fatal("split UTF-8 codepoint")
		}
		if fullHash != "" && fullHash != page.Hash {
			t.Fatal("hash changed between windows")
		}
		fullHash = page.Hash
		recovered = append(recovered, []byte(page.Content)...)
		if page.OmittedAfter == 0 {
			break
		}
		if page.NextOffset <= offset {
			t.Fatal("recovery made no progress")
		}
		offset = page.NextOffset
		if step == 63 {
			t.Fatal("bounded note could not be recovered")
		}
	}
	hash := sha256.Sum256(recovered)
	if hex.EncodeToString(hash[:]) != fullHash {
		t.Fatal("windows did not reconstruct full canonical hashed note")
	}
	ws, err := application.ResolveBrainWorkspace(application.WithRoot(context.Background(), root), ".")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(ws.Memory, "durable", "recipe.md")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	raw = append(raw, []byte("\nHuman annotation survives.\n")...)
	if err = os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	putCLINote(t, root, "durable/recipe.md", "updated generated paragraph")
	raw, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(raw, []byte("Human annotation survives.")) || !bytes.Contains(raw, []byte("updated generated paragraph")) {
		t.Fatal("durable upsert lost human/generated content")
	}
	if _, err = executeBrainCLI(t, root, "", "brain", "forget", ref); err == nil {
		t.Fatal("forget deleted a durable human note")
	}
}

func TestBrainSessionsForgetReplayAndOwnerReenable(t *testing.T) {
	isolateCLIBrain(t)
	root := tinyBrainProject(t)
	other := tinyBrainProject(t)
	first := ingestCLIEvent(t, root, learning.Event{Version: 1, Kind: "handoff", Topic: "task", Summary: "private-session-one", Session: "one", ProducerID: "test", Epoch: "v1", EventID: "handoff-one"})
	ingestCLIEvent(t, root, learning.Event{Version: 1, Kind: "handoff", Topic: "task", Summary: "private-session-two", Session: "two", ProducerID: "test", Epoch: "v1", EventID: "handoff-two"})
	out := mustBrainCLI(t, root, "", "brain", "recall", "private", "--session", "one", "--all-projects")
	if strings.Contains(string(out), "private-session-two") || !strings.Contains(string(out), "private-session-one") {
		t.Fatalf("session widened through all projects: %s", out)
	}
	if _, err := executeBrainCLI(t, other, "", "brain", "show", first.ID, "--session", "one"); err == nil {
		t.Fatal("qualified session ref escaped owner")
	}
	if _, err := executeBrainCLI(t, root, "", "brain", "forget", "--all", "--all-sessions"); err == nil {
		t.Fatal("ended-session cleanup accepted without owner confirmation")
	}
	mustBrainCLI(t, root, "", "brain", "forget", "--all", "--all-sessions", "--yes")
	out = mustBrainCLI(t, root, "", "brain", "recall", "private", "--session", "two")
	if strings.Contains(string(out), "private-session") {
		t.Fatalf("all-session cleanup left content: %s", out)
	}
	event := learning.Event{Version: 1, Kind: "correction", Origin: "user", Topic: "replay-topic", Summary: "replay lesson", ProducerID: "test", Epoch: "v1", EventID: "stable-event"}
	created := ingestCLIEvent(t, root, event)
	raw := mustBrainCLI(t, root, "", "brain", "forget", created.ID)
	var forgotten brain.ForgetResult
	if err := json.Unmarshal(raw, &forgotten); err != nil {
		t.Fatal(err)
	}
	if len(forgotten.Blocked) == 0 {
		t.Fatalf("forget omitted replay barrier: %s", raw)
	}
	ingestCLIEvent(t, root, event)
	event.EventID = "fresh-replay"
	ingestCLIEvent(t, root, event)
	out = mustBrainCLI(t, root, "", "brain", "recall", "replay lesson")
	if strings.Contains(string(out), "replay lesson") {
		t.Fatalf("replay resurrected forgotten topic: %s", out)
	}
	instruction, _ := json.Marshal(learning.Event{Version: 1, Kind: "correction", Topic: "replay-topic", Summary: "new owner instruction", ProducerID: "owner", Epoch: "v2", EventID: "new-instruction"})
	if _, err := executeBrainCLI(t, root, string(instruction), "brain", "reenable", created.ID, "--generation", fmt.Sprint(forgotten.Blocked[0].Generation)); err == nil {
		t.Fatal("automatic caller bypassed explicit owner confirmation")
	}
	enabled := mustBrainCLI(t, root, string(instruction), "brain", "reenable", created.ID, "--generation", fmt.Sprint(forgotten.Blocked[0].Generation), "--yes")
	var admission struct {
		Admission string `json:"admission"`
	}
	if err := json.Unmarshal(enabled, &admission); err != nil {
		t.Fatal(err)
	}
	if admission.Admission == "" {
		t.Fatal("explicit owner revival returned no producer admission")
	}
	event.EventID = "owner-admitted-event"
	event.Summary = "owner-admitted-newdetail"
	payload, _ := json.Marshal(event)
	mustBrainCLI(t, root, string(payload), "learn", "ingest", "--admission", admission.Admission)
	out = mustBrainCLI(t, root, "", "brain", "recall", "owner-admitted-newdetail")
	if !strings.Contains(string(out), "owner-admitted-newdetail") {
		t.Fatalf("new explicitly admitted observation did not reach global recall: %s", out)
	}
}

func TestBrainPolicyVaultExportControlsAndCollisions(t *testing.T) {
	isolateCLIBrain(t)
	root := tinyBrainProject(t)
	ref := putCLINote(t, root, "durable.md", "portable human note")
	ws, err := application.ResolveBrainWorkspace(application.WithRoot(context.Background(), root), ".")
	if err != nil {
		t.Fatal(err)
	}
	mustBrainCLI(t, root, "", "brain", "policy", "--share-reusable=true")
	mustBrainCLI(t, root, "", "brain", "policy", "--memory-enabled=false")
	projects, err := workspace.ProjectsContext(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range projects {
		if p.ProjectID == ws.ProjectID && (!p.Policy.ShareReusable || p.Policy.MemoryEnabled) {
			t.Fatal("writing one policy flag reset unrelated policy")
		}
	}
	mustBrainCLI(t, root, "", "brain", "policy", "--memory-enabled=true")
	destination := filepath.Join(t.TempDir(), "export")
	if _, err = executeBrainCLI(t, root, "", "brain", "export", destination, ref); err == nil {
		t.Fatal("export inferred owner without explicit selection")
	}
	mustBrainCLI(t, root, "", "brain", "export", destination, "--project", ws.ProjectID, "--all")
	if _, err = executeBrainCLI(t, root, "", "brain", "export", destination, "--project", ws.ProjectID, "--all"); err == nil {
		t.Fatal("export overwrote populated destination")
	}
	vault := filepath.Join(t.TempDir(), "dedicated")
	if err = os.Mkdir(vault, 0700); err != nil {
		t.Fatal(err)
	}
	mustBrainCLI(t, root, "", "brain", "vault", "preview", vault, "--project", ws.ProjectID, "--worktree", ws.WorktreeID)
	if _, err = executeBrainCLI(t, root, "", "brain", "vault", "bind", vault, "--project", ws.ProjectID, "--worktree", ws.WorktreeID); err == nil {
		t.Fatal("vault bind silently crossed sync boundary")
	}
	mustBrainCLI(t, root, "", "brain", "vault", "bind", vault, "--project", ws.ProjectID, "--worktree", ws.WorktreeID, "--yes")
	mustBrainCLI(t, t.TempDir(), "", "brain", "show", ref)
	mustBrainCLI(t, root, "", "brain", "vault", "unbind", "--project", ws.ProjectID, "--worktree", ws.WorktreeID, "--yes")
	if _, err = executeBrainCLI(t, root, "", "brain", "relocate", t.TempDir(), "--project", ws.ProjectID, "--worktree", ws.WorktreeID); err == nil {
		t.Fatal("source relocation inferred owner approval")
	}
}

func TestBrainProjectsPaginationReachesEveryRegisteredWorktree(t *testing.T) {
	isolateCLIBrain(t)
	for range 3 {
		mustBrainCLI(t, tinyBrainProject(t), "", "brain", "status")
	}
	type page struct {
		Projects   []workspace.ProjectInfo `json:"projects"`
		NextOffset int                     `json:"next_offset"`
		Omitted    int                     `json:"omitted"`
		More       bool                    `json:"more"`
		Recovery   string                  `json:"recovery"`
	}
	var first, last page
	if err := json.Unmarshal(mustBrainCLI(t, t.TempDir(), "", "brain", "projects", "--limit", "2"), &first); err != nil {
		t.Fatal(err)
	}
	if len(first.Projects) != 2 || first.NextOffset != 2 || first.Omitted != 1 || !first.More || !strings.Contains(first.Recovery, "--offset 2") {
		t.Fatalf("first bounded catalog page: %+v", first)
	}
	if err := json.Unmarshal(mustBrainCLI(t, t.TempDir(), "", "brain", "projects", "--limit", "2", "--offset", fmt.Sprint(first.NextOffset)), &last); err != nil {
		t.Fatal(err)
	}
	if len(last.Projects) != 1 || last.NextOffset != 3 || last.Omitted != 0 || last.More {
		t.Fatalf("tail catalog page unreachable: %+v", last)
	}
	seen := map[string]bool{}
	for _, entry := range append(first.Projects, last.Projects...) {
		key := entry.ProjectID + "/" + entry.WorktreeID
		if seen[key] {
			t.Fatal("duplicate identity between catalog pages")
		}
		seen[key] = true
	}
	var repeated page
	if err := json.Unmarshal(mustBrainCLI(t, t.TempDir(), "", "brain", "projects", "--limit", "2"), &repeated); err != nil {
		t.Fatal(err)
	}
	for i := range first.Projects {
		if first.Projects[i].ProjectID != repeated.Projects[i].ProjectID || first.Projects[i].WorktreeID != repeated.Projects[i].WorktreeID {
			t.Fatal("catalog pagination ordering changed without registry mutation")
		}
	}
}

func TestBrainLinkedWorktreesKeepCurrentAndSessionMemoryExact(t *testing.T) {
	isolateCLIBrain(t)
	primary, linked := t.TempDir(), t.TempDir()
	put := func(path, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, dir := range []string{"objects", "refs"} {
		if err := os.MkdirAll(filepath.Join(primary, ".git", dir), 0700); err != nil {
			t.Fatal(err)
		}
	}
	put(filepath.Join(primary, ".git", "HEAD"), "ref: refs/heads/main\n")
	put(filepath.Join(primary, ".git", "config"), "[core]\n repositoryformatversion = 0\n bare = false\n")
	admin := filepath.Join(primary, ".git", "worktrees", "linked")
	put(filepath.Join(linked, ".git"), "gitdir: "+admin+"\n")
	put(filepath.Join(admin, "commondir"), "../..\n")
	put(filepath.Join(admin, "gitdir"), filepath.Join(linked, ".git")+"\n")
	put(filepath.Join(admin, "HEAD"), "ref: refs/heads/linked\n")
	a := putCLINote(t, primary, "recipe.md", "worktreescope primary")
	b := putCLINote(t, linked, "recipe.md", "worktreescope linked")
	aw, err := application.ResolveBrainWorkspace(application.WithRoot(context.Background(), primary), ".")
	if err != nil {
		t.Fatal(err)
	}
	bw, err := application.ResolveBrainWorkspace(application.WithRoot(context.Background(), linked), ".")
	if err != nil {
		t.Fatal(err)
	}
	if aw.ProjectID != bw.ProjectID || aw.WorktreeID == bw.WorktreeID {
		t.Fatal("fixture did not establish distinct worktrees of one project")
	}
	out := mustBrainCLI(t, primary, "", "brain", "recall", "worktreescope")
	if !strings.Contains(string(out), a) || strings.Contains(string(out), b) {
		t.Fatalf("default recall leaked sibling worktree: %s", out)
	}
	out = mustBrainCLI(t, primary, "", "brain", "recall", "worktreescope", "--project", aw.ProjectID, "--worktree", bw.WorktreeID)
	if !strings.Contains(string(out), b) || strings.Contains(string(out), a) {
		t.Fatalf("explicit sibling selection failed: %s", out)
	}
	private := ingestCLIEvent(t, linked, learning.Event{Version: 1, Kind: "handoff", Topic: "linked-task", Summary: "linked-session-private", Session: "same-session", ProducerID: "test", Epoch: "v1", EventID: "linked-handoff"})
	if _, err = executeBrainCLI(t, primary, "", "brain", "show", private.ID, "--session", "same-session"); err == nil {
		t.Fatal("same session string authorized sibling worktree handoff")
	}
}

func TestBrainQualifiedProjectShowDoesNotNeedAnExistingRequestRoot(t *testing.T) {
	isolateCLIBrain(t)
	root := tinyBrainProject(t)
	ref := putCLINote(t, root, "note.md", "recover without a source cwd")
	missing := filepath.Join(t.TempDir(), "not-a-directory")
	out := mustBrainCLI(t, missing, "", "brain", "show", ref)
	if !strings.Contains(string(out), "recover without a source cwd") {
		t.Fatalf("qualified recovery assumed a source cwd: %s", out)
	}
}

func TestBrainVaultPreviewRefusesUnownedCollisionBeforePointerChange(t *testing.T) {
	isolateCLIBrain(t)
	root := tinyBrainProject(t)
	putCLINote(t, root, "recipe.md", "canonical note")
	ws, err := application.ResolveBrainWorkspace(application.WithRoot(context.Background(), root), ".")
	if err != nil {
		t.Fatal(err)
	}
	vault := t.TempDir()
	collision := filepath.Join(vault, "recipe.md")
	if err = os.WriteFile(collision, []byte("unowned vault document"), 0600); err != nil {
		t.Fatal(err)
	}
	raw := mustBrainCLI(t, root, "", "brain", "vault", "preview", vault, "--project", ws.ProjectID, "--worktree", ws.WorktreeID)
	var result struct {
		Preview brain.VaultPreview `json:"preview"`
	}
	if err = json.Unmarshal(raw, &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Preview.Collisions) == 0 {
		t.Fatalf("preview hid existing unowned collision: %s", raw)
	}
	if _, err = executeBrainCLI(t, root, "", "brain", "vault", "bind", vault, "--project", ws.ProjectID, "--worktree", ws.WorktreeID, "--yes"); err == nil {
		t.Fatal("vault bind overwrote an unowned document")
	}
	current, err := workspace.LookupContext(context.Background(), ws.ProjectID, ws.WorktreeID)
	if err != nil {
		t.Fatal(err)
	}
	if current.Memory != ws.Memory {
		t.Fatal("failed bind changed canonical registry pointer")
	}
	bytes, err := os.ReadFile(collision)
	if err != nil {
		t.Fatal(err)
	}
	if string(bytes) != "unowned vault document" {
		t.Fatal("failed bind modified unowned vault bytes")
	}
}

func TestBrainExplicitRelocatePreservesIdentityAndRejectsLiveCopies(t *testing.T) {
	isolateCLIBrain(t)
	root := tinyBrainProject(t)
	ref := putCLINote(t, root, "move.md", "identity-bound portable memory")
	ws, err := application.ResolveBrainWorkspace(application.WithRoot(context.Background(), root), ".")
	if err != nil {
		t.Fatal(err)
	}
	foreign := tinyBrainProject(t)
	mustBrainCLI(t, foreign, "", "brain", "status")
	if _, err = executeBrainCLI(t, root, "", "brain", "relocate", foreign, "--project", ws.ProjectID, "--worktree", ws.WorktreeID, "--yes"); err == nil {
		t.Fatal("relocation merged a live foreign directory")
	}
	moved := filepath.Join(t.TempDir(), "moved")
	if err = os.Rename(root, moved); err != nil {
		t.Fatal(err)
	}
	mustBrainCLI(t, t.TempDir(), "", "brain", "relocate", moved, "--project", ws.ProjectID, "--worktree", ws.WorktreeID, "--yes")
	current, err := workspace.LookupContext(context.Background(), ws.ProjectID, ws.WorktreeID)
	if err != nil {
		t.Fatal(err)
	}
	if current.Root != moved || current.ProjectID != ws.ProjectID || current.WorktreeID != ws.WorktreeID {
		t.Fatal("explicit relocation changed stable owner")
	}
	out := mustBrainCLI(t, moved, "", "brain", "recall", "identity-bound")
	if !strings.Contains(string(out), ref) {
		t.Fatalf("relocated owner lost canonical note refs: %s", out)
	}
	mustBrainCLI(t, root, "", "brain", "show", ref)
}

func TestBrainMaintainRefreshesDurableHumanEditsWithoutRewritingThem(t *testing.T) {
	isolateCLIBrain(t)
	root := tinyBrainProject(t)
	ref := putCLINote(t, root, "human.md", "original generated note")
	ws, err := application.ResolveBrainWorkspace(application.WithRoot(context.Background(), root), ".")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(ws.Memory, "human.md")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	raw = append(raw, []byte("\nHumanexclusiveannotation stays canonical.\n")...)
	if err = os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	mustBrainCLI(t, root, "", "brain", "maintain", "--max-notes", "8")
	out := mustBrainCLI(t, root, "", "brain", "recall", "Humanexclusiveannotation")
	if !strings.Contains(string(out), ref) || !strings.Contains(string(out), "Humanexclusiveannotation") {
		t.Fatalf("bounded maintenance did not refresh canonical human edit: %s", out)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(raw, after) {
		t.Fatal("maintenance rewrote durable human bytes")
	}
}
