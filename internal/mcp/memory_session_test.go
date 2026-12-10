package mcp

import (
	"context"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/neur0map/prowl/internal/brain"
	"github.com/neur0map/prowl/internal/workspace"
)

func TestMemoryTransportExplicitEmptyContextSessionDoesNotUseEnvironment(t *testing.T) {
	t.Setenv("PROWL_SESSION_ID", "environment-session")
	owner := brain.Owner{ProjectID: strings.Repeat("4", 32), WorktreeID: strings.Repeat("e", 32)}
	binding := brain.Binding{Owner: owner, SourceRoot: t.TempDir(), MemoryRoot: t.TempDir(), Available: true, PolicyVersion: 1, Policy: workspace.Policy{MemoryEnabled: true}}
	catalog, err := brain.Open(context.Background(), brain.Options{Home: t.TempDir(), Create: true, Registry: mcpMemoryRegistry{binding}})
	if err != nil {
		t.Fatal(err)
	}
	defer catalog.Close()
	ws := &workspace.Workspace{Root: binding.SourceRoot, ProjectID: owner.ProjectID, WorktreeID: owner.WorktreeID}
	session := connectBrainMCP(t, brain.WithSession(context.Background(), ""), ServerOptions{Surface: SurfaceCore, Workspace: ws, Brain: catalog})
	args := map[string]any{"v": 1, "kind": "handoff", "origin": "agent", "topic": "explicit empty session", "summary": "Do not borrow another task session.", "producer_id": "session-test", "event_id": "empty-context"}
	denied, err := session.CallTool(context.Background(), &sdk.CallToolParams{Name: "record_observation", Arguments: args})
	if err != nil || !denied.IsError {
		t.Fatalf("empty context session borrowed environment authority: %+v %v", denied, err)
	}
	args["session"] = "actual-request"
	var receipt observationOut
	callBrainMCP(t, session, "record_observation", args, &receipt)
	if len(receipt.Refs) != 1 {
		t.Fatalf("explicit request session did not override empty context: %+v", receipt)
	}
	var recalled memoryRecallOut
	callBrainMCP(t, session, "recall_knowledge", map[string]any{"query": "borrow another task"}, &recalled)
	if len(recalled.Memories) != 0 {
		t.Fatalf("empty context recalled a nonempty session: %+v", recalled)
	}
	callBrainMCP(t, session, "recall_knowledge", map[string]any{"query": "borrow another task", "session": "actual-request"}, &recalled)
	if len(recalled.Memories) != 1 {
		t.Fatalf("explicit request session lost: %+v", recalled)
	}
}
