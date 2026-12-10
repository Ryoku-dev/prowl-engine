package mcp

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/neur0map/prowl/internal/brain"
	contextpacket "github.com/neur0map/prowl/internal/context"
	"github.com/neur0map/prowl/internal/knowledge"
	"github.com/neur0map/prowl/internal/learning"
	"github.com/neur0map/prowl/internal/workspace"
)

func TestMemoryOnlyContextHonorsAutomaticOptOutAndKeepsDurableNotes(t *testing.T) {
	for _, mode := range []string{"eager-context", "workspace-config", "environment"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("PROWL_LEARNING", "on")
			owner := brain.Owner{ProjectID: strings.Repeat("5", 32), WorktreeID: strings.Repeat("f", 32)}
			binding := brain.Binding{Owner: owner, SourceRoot: t.TempDir(), MemoryRoot: t.TempDir(), Available: true, PolicyVersion: 1, Policy: workspace.Policy{MemoryEnabled: true}}
			catalog, err := brain.Open(context.Background(), brain.Options{Home: t.TempDir(), Create: true, Registry: mcpMemoryRegistry{binding}})
			if err != nil {
				t.Fatal(err)
			}
			defer catalog.Close()
			ws := &workspace.Workspace{Root: binding.SourceRoot, Path: t.TempDir(), ProjectID: owner.ProjectID, WorktreeID: owner.WorktreeID, DB: filepath.Join(t.TempDir(), "unopened-index.db")}
			receipt, err := catalog.Observe(context.Background(), brain.Observation{Key: brain.EventKey{Owner: owner, ProducerID: "mcp-optout", ID: "automatic"}, Origin: brain.Origin{Owner: owner, Root: binding.SourceRoot}, Event: learning.Event{Version: 1, Kind: "correction", Origin: "user", Topic: "automatic opt-out", Summary: "AUTOMATIC_OPT_OUT_MARKER"}})
			if err != nil || len(receipt.Refs) != 1 {
				t.Fatalf("automatic fixture: %+v %v", receipt, err)
			}
			automatic := receipt.Refs[0]
			durable, err := catalog.PutNote(context.Background(), brain.PutNoteRequest{Owner: owner, Note: knowledge.NotebookNote{Path: "durable/optout.md", Kind: knowledge.NotebookDurable, Document: &knowledge.Document{Type: "Claim", Title: "DURABLE_OPT_OUT_MARKER", Body: []byte("Keep explicit durable notes readable."), Prowl: knowledge.Metadata{ID: "durable-optout"}}}})
			if err != nil {
				t.Fatal(err)
			}
			var loads, before atomic.Int32
			options := ServerOptions{Surface: SurfaceCore, Workspace: ws, Brain: catalog, BeforeCall: func(context.Context) error { before.Add(1); return context.Canceled }}
			if mode == "eager-context" {
				options.Context = &contextpacket.Service{Root: binding.SourceRoot, Brain: catalog, MemoryOwner: owner, IgnoreAutomatic: true}
			} else {
				options.LoadSource = func(context.Context) (SourceServices, error) { loads.Add(1); return SourceServices{}, context.Canceled }
			}
			session := connectBrainMCP(t, context.Background(), options)
			ids := []string{automatic.String(), durable.String()}
			get := func() contextpacket.Packet {
				t.Helper()
				var packet contextpacket.Packet
				callBrainMCP(t, session, "get_context", map[string]any{"ids": ids, "mode": "full", "budget_bytes": 12000, "response_bytes": 16000}, &packet)
				return packet
			}
			has := func(packet contextpacket.Packet, id string) bool {
				for _, item := range packet.Items {
					if item.ID == id {
						return true
					}
				}
				return false
			}
			if mode != "eager-context" {
				packet := get()
				if !has(packet, automatic.String()) || !has(packet, durable.String()) {
					t.Fatalf("enabled fixture is not readable: %+v", packet)
				}
			}
			switch mode {
			case "workspace-config":
				if err := os.WriteFile(filepath.Join(ws.Path, "learning.toml"), []byte("enabled = false\n"), 0600); err != nil {
					t.Fatal(err)
				}
			case "environment":
				t.Setenv("PROWL_LEARNING", "off")
			}
			packet := get()
			if has(packet, automatic.String()) || !has(packet, durable.String()) {
				t.Fatalf("automatic opt-out failed or durable note hidden: %+v", packet)
			}
			batch := callBrainMCP(t, session, "batch_context", map[string]any{"requests": []map[string]any{{"ids": ids, "mode": "full", "budget_bytes": 12000}}, "response_bytes": 16000}, nil)
			raw, err := json.Marshal(batch.StructuredContent)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(raw), "AUTOMATIC_OPT_OUT_MARKER") || !strings.Contains(string(raw), "DURABLE_OPT_OUT_MARKER") {
				t.Fatalf("batch bypassed automatic opt-out or hid durable note: %s", raw)
			}
			if mode == "workspace-config" {
				// Invalid strict settings must fail closed, not silently re-enable memory.
				if err := os.WriteFile(filepath.Join(ws.Path, "learning.toml"), []byte("enabled = false\nunknown_setting = true\n"), 0600); err != nil {
					t.Fatal(err)
				}
				denied, err := session.CallTool(context.Background(), &sdk.CallToolParams{Name: "get_context", Arguments: map[string]any{"ids": ids}})
				if err != nil || !denied.IsError {
					t.Fatalf("invalid learning settings were ignored: %+v %v", denied, err)
				}
			}
			if loads.Load() != 0 || before.Load() != 0 {
				t.Fatalf("memory opt-out started source: loads=%d before=%d", loads.Load(), before.Load())
			}
			if _, err := os.Stat(ws.DB); !os.IsNotExist(err) {
				t.Fatalf("memory created source DB: %v", err)
			}
		})
	}
}
