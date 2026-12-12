package mcp

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/neur0map/prowl/internal/capability"
	contextpacket "github.com/neur0map/prowl/internal/context"
	"github.com/neur0map/prowl/internal/query"
	"github.com/neur0map/prowl/internal/store"
)

func TestParseSurfaceRejectsUnknownValues(t *testing.T) {
	for _, value := range []string{"legacy", "core", "research", "all"} {
		surface, err := ParseSurface(value)
		if err != nil || string(surface) != value {
			t.Fatalf("ParseSurface(%q) = %q, %v", value, surface, err)
		}
	}
	if _, err := ParseSurface("everything"); err == nil {
		t.Fatal("unknown MCP surface accepted")
	}
}

func TestCoreSurfaceKeepsCompactDescriptors(t *testing.T) {
	database, err := store.Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	catalog, err := capability.BuiltinCatalog()
	if err != nil {
		t.Fatal(err)
	}
	service := &contextpacket.Service{Store: database, Root: t.TempDir()}
	core := NewServerWithOptions(query.New(database), database, "test", nil, nil, nil, ServerOptions{Surface: SurfaceCore, Context: service, Capabilities: catalog})

	coreTools := listToolDescriptors(t, core)
	coreJSON, _ := json.Marshal(coreTools)
	// A budget instead, so descriptor growth stays visible and deliberate. Every
	// MCP client pays these bytes at connect. Raise this consciously, and if it is
	// startup cost you are chasing, the four biggest tools are half the payload.
	if len(coreJSON) > 24000 {
		t.Fatalf("core descriptor bytes = %d, budget 24000; trim a schema or raise the budget on purpose", len(coreJSON))
	}
}

func listToolDescriptors(t *testing.T, server *sdk.Server) []*sdk.Tool {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	serverTransport, clientTransport := sdk.NewInMemoryTransports()
	go func() { _ = server.Run(ctx, serverTransport) }()
	client := sdk.NewClient(&sdk.Implementation{Name: "v2-test", Version: "1"}, nil)
	session, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	result, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	return result.Tools
}

func equalStrings(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}
