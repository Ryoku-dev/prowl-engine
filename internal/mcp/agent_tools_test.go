package mcp

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/neur0map/prowl/internal/artifact"
	"github.com/neur0map/prowl/internal/brain"
	"github.com/neur0map/prowl/internal/config"
	contextpacket "github.com/neur0map/prowl/internal/context"
	"github.com/neur0map/prowl/internal/index"
	"github.com/neur0map/prowl/internal/knowledge"
	"github.com/neur0map/prowl/internal/knowledge/okfv01"
	"github.com/neur0map/prowl/internal/query"
	"github.com/neur0map/prowl/internal/store"
	"github.com/neur0map/prowl/internal/workspace"
)

func TestAgentMCPToolsKeepMemoryScopedAndBoundCompleteReplies(t *testing.T) {
	t.Setenv("PROWL_BRAIN_HOME", t.TempDir())
	root := t.TempDir()
	ws, err := workspace.Create(root)
	if err != nil {
		t.Fatal(err)
	}
	ws, err = workspace.ResolveContext(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	memoryCatalog, err := brain.Open(context.Background(), brain.Options{Create: true})
	if err != nil {
		t.Fatal(err)
	}
	defer memoryCatalog.Close()
	cfg := config.Default()
	cfg.AI.Enabled = false
	if err := config.Save(ws.Path, cfg); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "alpha.go"), []byte("package fixture\nfunc Alpha() string { return \"indexed\" }\n"), 0600); err != nil {
		t.Fatal(err)
	}
	database, err := store.Open(ws.DB)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if _, err := index.IndexWithOptions(database, root, index.Options{Languages: []string{"go"}}); err != nil {
		t.Fatal(err)
	}
	repository := knowledge.NewRepository(ws.Knowledge, okfv01.Codec{})
	if err := repository.Init(); err != nil {
		t.Fatal(err)
	}
	service := &contextpacket.Service{Store: database, Knowledge: repository, Root: root, Brain: memoryCatalog, MemoryOwner: brain.Owner{ProjectID: ws.ProjectID, WorktreeID: ws.WorktreeID}}
	server := NewServerWithOptions(query.New(database), database, "test", nil, nil, nil, ServerOptions{Surface: SurfaceCore, Context: service, Knowledge: repository, Root: root, Workspace: ws, Brain: memoryCatalog})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	serverTransport, clientTransport := sdk.NewInMemoryTransports()
	go func() { _ = server.Run(ctx, serverTransport) }()
	client := sdk.NewClient(&sdk.Implementation{Name: "agent-intelligence-test", Version: "1"}, nil)
	session, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	call := func(name string, args map[string]any) *sdk.CallToolResult {
		t.Helper()
		result, err := session.CallTool(ctx, &sdk.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatal(err)
		}
		if result.IsError {
			data, _ := json.Marshal(result)
			t.Fatalf("%s failed: %s", name, data)
		}
		return result
	}
	call("record_observation", map[string]any{"v": 1, "kind": "correction", "origin": "user", "topic": "build tag", "summary": "Use sqlite_fts5 for this project."})
	memory := call("recall_knowledge", map[string]any{"query": "sqlite"})
	raw, err := json.Marshal(memory.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "sqlite_fts5") {
		t.Fatalf("automatic observation was not recalled: %s", raw)
	}
	search := call("search_context", map[string]any{"query": "Alpha", "response_bytes": 1800})
	wire, err := json.Marshal(search)
	if err != nil {
		t.Fatal(err)
	}
	if len(wire) > 1800 {
		t.Fatalf("MCP framing excluded from byte budget: %d", len(wire))
	}
	batch := call("batch_context", map[string]any{"requests": []map[string]any{{"question": "Alpha", "mode": "standard", "budget_tokens": 500}, {"question": "Alpha", "mode": "standard", "budget_tokens": 500}}, "response_bytes": 8000})
	wire, err = json.Marshal(batch)
	if err != nil {
		t.Fatal(err)
	}
	if len(wire) > 8000 {
		t.Fatalf("shared MCP budget exceeded: %d", len(wire))
	}
	raw, err = json.Marshal(batch.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"kind":"reference"`) {
		t.Fatalf("batch did not recoverably deduplicate evidence: %s", raw)
	}
	outputs, err := artifact.ForWorkspace(ctx, database, ws)
	if err != nil {
		t.Fatal(err)
	}
	retained, err := outputs.Ingest(ctx, "compiler", strings.NewReader("undefined symbol Alpha"))
	if err != nil {
		t.Fatal(err)
	}
	output := call("output_context", map[string]any{"handle": retained.Artifact.ID, "bytes": 100})
	raw, err = json.Marshal(output.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "undefined symbol Alpha") {
		t.Fatalf("retained output was not recovered: %s", raw)
	}
	call("traverse_graph", map[string]any{"path": "alpha.go", "depth": 1})
	call("orient_project", map[string]any{"max_nodes": 16, "max_edges": 32})
}
