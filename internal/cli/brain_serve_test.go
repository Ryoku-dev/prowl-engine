package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/neur0map/prowl/internal/application"
	"github.com/neur0map/prowl/internal/capability"
	mcpserver "github.com/neur0map/prowl/internal/mcp"
)

func TestBrainServeDiscoveryAndMemoryDoNotLoadMalformedSource(t *testing.T) {
	isolateCLIBrain(t)
	root := tinyBrainProject(t)
	ref := putCLINote(t, root, "recipe.md", "deferred source startup memory")
	ctx, cancel := context.WithTimeout(application.WithRoot(context.Background(), root), 5*time.Second)
	defer cancel()
	b, err := application.OpenBrain(ctx, ".")
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if err = os.MkdirAll(b.Workspace.Path, 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(b.Workspace.Path, "config.toml"), []byte("malformed = [\n"), 0600); err != nil {
		t.Fatal(err)
	}
	capabilities, err := capability.BuiltinCatalog()
	if err != nil {
		t.Fatal(err)
	}
	source := &serveSource{parent: ctx, root: b.Workspace.Root, owner: b.Owner}
	defer source.close()
	var loads atomic.Int32
	server := mcpserver.NewServerWithOptions(nil, nil, "test", nil, nil, nil, mcpserver.ServerOptions{Surface: mcpserver.SurfaceAll, Workspace: b.Workspace, Brain: b.Catalog, Root: b.Workspace.Root, Capabilities: capabilities, LoadSource: func(ctx context.Context) (mcpserver.SourceServices, error) { loads.Add(1); return source.load(ctx) }})
	serverTransport, clientTransport := sdk.NewInMemoryTransports()
	done := make(chan error, 1)
	go func() { done <- server.Run(ctx, serverTransport) }()
	client := sdk.NewClient(&sdk.Implementation{Name: "brain-cli-lazy-test", Version: "1"}, nil)
	session, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		session.Close()
		cancel()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Error("server did not stop after client close")
		}
	}()
	if _, err = session.ListTools(ctx, nil); err != nil {
		t.Fatal(err)
	}
	for _, call := range []struct {
		name string
		args map[string]any
	}{{"recall_knowledge", map[string]any{"query": "deferred", "response_bytes": 2048}}, {"show_memory", map[string]any{"ref": ref, "response_bytes": 2048}}} {
		result, err := session.CallTool(ctx, &sdk.CallToolParams{Name: call.name, Arguments: call.args})
		if err != nil || result.IsError {
			t.Fatalf("memory/discovery reached malformed source config: %s: %v %+v", call.name, err, result)
		}
	}
	if loads.Load() != 0 || source.project != nil || source.fresh != nil {
		t.Fatal("tool discovery or memory initialized source graph/watcher")
	}
	if _, err = os.Stat(b.Workspace.DB); !os.IsNotExist(err) {
		t.Fatalf("memory-only MCP created source DB: %v", err)
	}
	result, err := session.CallTool(ctx, &sdk.CallToolParams{Name: "find_symbol", Arguments: map[string]any{"name": "main"}})
	if err != nil {
		t.Fatal(err)
	}
	if !result.IsError || loads.Load() != 1 {
		t.Fatalf("actual source query did not lazily enforce malformed configuration: %+v loads=%d", result, loads.Load())
	}
}

func TestBrainServeUnattachedSourceFailsWithAttachRecovery(t *testing.T) {
	source := &serveSource{parent: context.Background()}
	defer source.close()
	if _, err := source.load(context.Background()); err == nil || !strings.Contains(err.Error(), "projects attach") {
		t.Fatalf("unattached source load scanned cwd or lacked recovery: %v", err)
	}
	if source.project != nil || source.fresh != nil {
		t.Fatal("unattached source load retained source services")
	}
}
