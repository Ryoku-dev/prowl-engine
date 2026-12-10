package mcp

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/neur0map/prowl/internal/brain"
	"github.com/neur0map/prowl/internal/knowledge"
	"github.com/neur0map/prowl/internal/workspace"
)

type mcpMemoryRegistry []brain.Binding

func (registry mcpMemoryRegistry) LookupTx(ctx context.Context, _ *sql.Tx, owner brain.Owner) (brain.Binding, error) {
	if err := ctx.Err(); err != nil {
		return brain.Binding{}, err
	}
	for _, binding := range registry {
		if binding.Owner == owner {
			return binding, nil
		}
	}
	return brain.Binding{}, brain.ErrNotFound
}
func (registry mcpMemoryRegistry) SelectTx(ctx context.Context, _ *sql.Tx, current brain.Owner, selection brain.Selection) ([]brain.Binding, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var selected []brain.Binding
	for _, binding := range registry {
		switch selection.Mode {
		case "", brain.SelectCurrent:
			if binding.Owner != current {
				continue
			}
		case brain.SelectProjects:
			if !slices.Contains(selection.ProjectIDs, binding.Owner.ProjectID) {
				continue
			}
		case brain.SelectAll:
		default:
			return nil, brain.ErrInvalid
		}
		if len(selection.WorktreeIDs) != 0 && !slices.Contains(selection.WorktreeIDs, binding.Owner.WorktreeID) {
			continue
		}
		selected = append(selected, binding)
	}
	return selected, nil
}

func TestMemoryTransportScopesSessionsAndQualifiedRecovery(t *testing.T) {
	t.Setenv("PROWL_BRAIN_HOME", t.TempDir())
	t.Setenv("PROWL_SESSION_ID", "environment-session")
	owners := []brain.Owner{{ProjectID: strings.Repeat("1", 32), WorktreeID: strings.Repeat("a", 32)}, {ProjectID: strings.Repeat("1", 32), WorktreeID: strings.Repeat("b", 32)}, {ProjectID: strings.Repeat("2", 32), WorktreeID: strings.Repeat("c", 32)}}
	registry := mcpMemoryRegistry{}
	for _, owner := range owners {
		registry = append(registry, brain.Binding{Owner: owner, SourceRoot: t.TempDir(), MemoryRoot: t.TempDir(), Policy: workspace.Policy{MemoryEnabled: true}, PolicyVersion: 1, Available: true})
	}
	catalog, err := brain.Open(context.Background(), brain.Options{Home: t.TempDir(), Create: true, Registry: registry})
	if err != nil {
		t.Fatal(err)
	}
	defer catalog.Close()
	sessions := make([]*sdk.ClientSession, len(owners))
	for i, owner := range owners {
		ws := &workspace.Workspace{ProjectID: owner.ProjectID, WorktreeID: owner.WorktreeID, Root: registry[i].SourceRoot}
		sessions[i] = connectBrainMCP(t, context.Background(), ServerOptions{Surface: SurfaceCore, Workspace: ws, Brain: catalog, LoadSource: func(context.Context) (SourceServices, error) {
			t.Error("memory initialized source")
			return SourceServices{}, context.Canceled
		}})
	}
	var refs []brain.Ref
	for i, owner := range owners {
		ref, err := catalog.PutNote(context.Background(), brain.PutNoteRequest{Owner: owner, Note: knowledge.NotebookNote{Path: "durable/shared.md", Kind: knowledge.NotebookDurable, Document: &knowledge.Document{Type: "Claim", Title: "Shared local ID", Body: []byte("selector needle project " + owner.WorktreeID), Prowl: knowledge.Metadata{ID: "same-local-id"}}}})
		if err != nil {
			t.Fatal(err)
		}
		if ref.Owner != owner {
			t.Fatalf("owner lost: %+v", ref)
		}
		refs = append(refs, ref)
		var receipt observationOut
		callBrainMCP(t, sessions[i], "record_observation", map[string]any{"v": 1, "kind": "handoff", "origin": "agent", "topic": "private task", "summary": "selector needle private handoff " + owner.WorktreeID, "session": "session-a", "producer_id": "scope-test", "event_id": "handoff-a"}, &receipt)
		if len(receipt.Refs) != 1 {
			t.Fatalf("handoff receipt: %+v", receipt)
		}
	}
	if refs[0].ID != refs[1].ID || refs[0].ID != refs[2].ID || refs[0].String() == refs[1].String() {
		t.Fatalf("same local ID lost owner qualification: %+v", refs)
	}
	recall := func(args map[string]any) memoryRecallOut {
		t.Helper()
		var out memoryRecallOut
		callBrainMCP(t, sessions[0], "recall_knowledge", args, &out)
		return out
	}
	current := recall(map[string]any{"query": "selector needle", "session": "session-a", "limit": 40, "response_bytes": 12000})
	if len(current.Memories) != 2 {
		t.Fatalf("current owner+session recall: %+v", current)
	}
	for _, item := range current.Memories {
		if item.Owner != owners[0] {
			t.Fatalf("foreign owner leaked: %+v", item)
		}
	}
	for _, session := range []string{"session-b", ""} {
		out := recall(map[string]any{"query": "selector needle", "session": session, "all_projects": true, "limit": 40, "response_bytes": 12000})
		if len(out.Memories) != 3 {
			t.Fatalf("session %q leaked handoff: %+v", session, out)
		}
		for _, item := range out.Memories {
			if item.Scope == brain.ScopeSession {
				t.Fatalf("handoff leaked to session %q", session)
			}
		}
	}
	named := recall(map[string]any{"query": "selector needle", "project": owners[0].ProjectID, "session": "session-a", "limit": 40, "response_bytes": 12000})
	if len(named.Memories) != 3 {
		t.Fatalf("named project must include sibling non-session notes, not sibling handoff: %+v", named)
	}
	foreign := recall(map[string]any{"query": "selector needle", "project": owners[2].ProjectID, "session": "session-a", "limit": 1, "response_bytes": 3000})
	if len(foreign.Memories) != 1 || foreign.Memories[0].Ref != refs[2].String() {
		t.Fatalf("selection was not applied before limit: %+v", foreign)
	}
	var recovered memoryWindow
	callBrainMCP(t, sessions[0], "show_memory", map[string]any{"ref": refs[2].String()}, &recovered)
	if recovered.Owner != owners[2] || !strings.Contains(recovered.Text, owners[2].WorktreeID) {
		t.Fatalf("qualified foreign recovery: %+v", recovered)
	}
	var foreignHandoff observationOut
	callBrainMCP(t, sessions[2], "record_observation", map[string]any{"v": 1, "kind": "handoff", "origin": "agent", "topic": "another task", "summary": "foreign private handoff", "session": "session-a", "producer_id": "scope-test", "event_id": "handoff-foreign"}, &foreignHandoff)
	denied, err := sessions[0].CallTool(context.Background(), &sdk.CallToolParams{Name: "show_memory", Arguments: map[string]any{"ref": foreignHandoff.Refs[0], "session": "session-a", "all_projects": true}})
	if err != nil || !denied.IsError {
		t.Fatalf("explicit foreign handoff leaked: %+v %v", denied, err)
	}
	// No captured workspace means no session authority, even with a matching key.
	unattached := connectBrainMCP(t, context.Background(), ServerOptions{Surface: SurfaceCore, Brain: catalog})
	callBrainMCP(t, unattached, "show_memory", map[string]any{"ref": refs[2].String()}, &recovered)
	denied, err = unattached.CallTool(context.Background(), &sdk.CallToolParams{Name: "show_memory", Arguments: map[string]any{"ref": foreignHandoff.Refs[0], "session": "session-a"}})
	if err != nil || !denied.IsError {
		t.Fatalf("unattached session authority leaked: %+v %v", denied, err)
	}
}

func TestShowMemoryPreservesCanonicalBytesHashAndCompleteEnvelopeBudget(t *testing.T) {
	owner := brain.Owner{ProjectID: strings.Repeat("3", 32), WorktreeID: strings.Repeat("d", 32)}
	binding := brain.Binding{Owner: owner, SourceRoot: t.TempDir(), MemoryRoot: t.TempDir(), Policy: workspace.Policy{MemoryEnabled: true}, PolicyVersion: 1, Available: true}
	catalog, err := brain.Open(context.Background(), brain.Options{Home: t.TempDir(), Create: true, Registry: mcpMemoryRegistry{binding}})
	if err != nil {
		t.Fatal(err)
	}
	defer catalog.Close()
	ref, err := catalog.PutNote(context.Background(), brain.PutNoteRequest{Owner: owner, Note: knowledge.NotebookNote{Path: "durable/utf8.md", Kind: knowledge.NotebookDurable, Document: &knowledge.Document{Type: "Claim", Title: "Window Ω", Body: []byte(strings.Repeat("canonical 界é text\n", 400)), Prowl: knowledge.Metadata{ID: "utf8-note"}}}})
	if err != nil {
		t.Fatal(err)
	}
	// Durable annotations outside the generated block are canonical, including
	// their exact formatting; show must never re-marshal them into different bytes.
	path := filepath.Join(binding.MemoryRoot, "durable", "utf8.md")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	raw = append(raw, []byte("\nHuman annotation: 界 Ω\n")...)
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := catalog.Refresh(context.Background(), brain.RefreshRequest{Access: brain.Access{Current: owner}}); err != nil {
		t.Fatal(err)
	}
	session := connectBrainMCP(t, context.Background(), ServerOptions{Surface: SurfaceCore, Brain: catalog, Workspace: &workspace.Workspace{Root: binding.SourceRoot, ProjectID: owner.ProjectID, WorktreeID: owner.WorktreeID}})
	hash := sha256.Sum256(raw)
	var recovered strings.Builder
	offset := 0
	for offset < len(raw) {
		var window memoryWindow
		result := callBrainMCP(t, session, "show_memory", map[string]any{"ref": ref.String(), "offset": offset, "bytes": 65536, "response_bytes": 2400}, &window)
		envelope, _ := json.Marshal(result)
		if len(envelope) > 2400 || !utf8.ValidString(window.Text) || window.Hash != hex.EncodeToString(hash[:]) || window.TotalBytes != len(raw) || window.Offset != offset || window.NextOffset <= offset {
			t.Fatalf("invalid bounded canonical window: bytes=%d %+v", len(envelope), window)
		}
		if window.NextOffset < len(raw) && (window.Complete || window.Recovery == "" || len(window.Omissions) == 0) {
			t.Fatalf("missing recovery metadata: %+v", window)
		}
		recovered.WriteString(window.Text)
		offset = window.NextOffset
	}
	if recovered.String() != string(raw) {
		t.Fatal("windows normalized or lost canonical bytes")
	}
	denied, err := session.CallTool(context.Background(), &sdk.CallToolParams{Name: "show_memory", Arguments: map[string]any{"ref": ref.String(), "response_bytes": 10}})
	if err != nil || !denied.IsError {
		t.Fatalf("impossible envelope budget returned oversized success: %+v %v", denied, err)
	}
}
