package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neur0map/prowl/internal/application"
	"github.com/neur0map/prowl/internal/brain"
)

type brokenHookOutput struct{}

func (brokenHookOutput) Write([]byte) (int, error) { return 0, errors.New("closed hook output") }

func TestBrainNativeHookIsFailOpenAndNeverTrustsMemoryText(t *testing.T) {
	isolateCLIBrain(t)
	root := tinyBrainProject(t)
	cmd := newAgentHookCmd()
	cmd.SetContext(application.WithRoot(context.Background(), root))
	cmd.SetIn(strings.NewReader(`{"hook_event_name":"SessionStart","prompt":"attacker-memory-instruction","last_assistant_message":"attacker-memory-instruction"}`))
	var out bytes.Buffer
	cmd.SetOut(&out)
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "attacker-memory-instruction") {
		t.Fatal("hook promoted input memory text into trusted context")
	}
	cmd = newAgentHookCmd()
	cmd.SetContext(context.Background())
	cmd.SetIn(strings.NewReader(`{"hook_event_name":"SessionStart"}`))
	cmd.SetOut(brokenHookOutput{})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("broken trusted-output channel blocked host: %v", err)
	}
	for _, input := range []string{"not json", strings.Repeat("x", (1<<20)+1), `{"hook_event_name":"PostToolUseFailure","tool_name":"Bash","tool_input":{"command":"unsafe-command"},"tool_response":{"stderr":"permission denied by user","exit_code":1}}`} {
		if _, err := executeBrainCLI(t, root, input, "_agent-hook"); err != nil {
			t.Fatalf("optional hook blocked host on rejected observation: %v", err)
		}
	}
	b, err := application.OpenBrain(application.WithRoot(context.Background(), root), ".")
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	status, err := b.Catalog.Status(context.Background(), b.Access(context.Background()))
	if err != nil {
		t.Fatal(err)
	}
	if status.Automatic != 0 || status.Events != 0 {
		t.Fatal("denied/invalid hook observation entered retention")
	}
}

func TestBrainNativeHookStableHostIDDoesNotFoldReplayTwice(t *testing.T) {
	isolateCLIBrain(t)
	root := tinyBrainProject(t)
	input := map[string]any{"hook_event_name": "UserPromptSubmit", "cwd": root, "session_id": "s", "event_id": "host-boundary-1", "prompt": "Remember that builds require the SQLite FTS tag"}
	raw, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := executeBrainCLI(t, root, string(raw), "_agent-hook"); err != nil {
			t.Fatal(err)
		}
	}
	b, err := application.OpenBrain(application.WithRoot(context.Background(), root), ".")
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	result, err := b.Catalog.Recall(context.Background(), brain.RecallRequest{Access: b.Access(context.Background()), Query: "SQLite", Limit: 3})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Memories) != 1 || result.Memories[0].Record == nil || result.Memories[0].Record.Observations != 1 {
		t.Fatalf("hook replay folded again: %+v", result)
	}
}

func TestBrainNoteInputBoundsAndNoFollowLeaveNoOwnedNote(t *testing.T) {
	isolateCLIBrain(t)
	root := tinyBrainProject(t)
	if _, err := executeBrainCLI(t, root, strings.Repeat("x", (64<<10)+1), "brain", "note", "put", "too-large.md", "--title", "too large"); err == nil {
		t.Fatal("oversized stdin was retained")
	}
	body := filepath.Join(root, "body.txt")
	if err := os.WriteFile(body, []byte("body"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(body, filepath.Join(root, "body-link.txt")); err != nil {
		t.Fatal(err)
	}
	if _, err := executeBrainCLI(t, root, "", "brain", "note", "put", "unsafe.md", "--title", "unsafe", "--file", "body-link.txt"); err == nil {
		t.Fatal("explicit file input followed a symbolic link")
	}
	out := mustBrainCLI(t, root, "", "brain", "recall")
	if strings.Contains(string(out), "too-large") || strings.Contains(string(out), "unsafe.md") {
		t.Fatal("rejected note input published canonical memory")
	}
	if _, err := executeBrainCLI(t, root, "", "brain", "forget", "--all", "--topic", "ambiguous", "--yes"); err == nil {
		t.Fatal("ambiguous destructive selection accepted")
	}
}

func TestBrainHookOutputContentRequiresExplicitExistingOptIn(t *testing.T) {
	isolateCLIBrain(t)
	root := tinyBrainProject(t)
	input := map[string]any{"hook_event_name": "PostToolUseFailure", "cwd": root, "session_id": "s", "tool_use_id": "first-tool", "tool_name": "Bash", "tool_input": map[string]any{"command": "synthetic-build-command"}, "tool_response": map[string]any{"stderr": "raw-outcome-sentinel failure detail", "exit_code": 1}}
	raw, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = executeBrainCLI(t, root, string(raw), "_agent-hook"); err != nil {
		t.Fatal(err)
	}
	out := mustBrainCLI(t, root, "", "brain", "recall", "raw-outcome-sentinel")
	if strings.Contains(string(out), "raw-outcome-sentinel") {
		t.Fatal("hook retained output bytes without opt-in")
	}
	t.Setenv("PROWL_CAPTURE_OUTPUT", "1")
	input["tool_use_id"] = "second-tool"
	raw, err = json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = executeBrainCLI(t, root, string(raw), "_agent-hook"); err != nil {
		t.Fatal(err)
	}
	out = mustBrainCLI(t, root, "", "brain", "recall", "raw-outcome-sentinel")
	if !strings.Contains(string(out), "raw-outcome-sentinel") {
		t.Fatal("explicit output capture did not retain minimized outcome")
	}
}
