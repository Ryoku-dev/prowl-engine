package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/neur0map/prowl/internal/brain"
	"github.com/neur0map/prowl/internal/capability"
	contextpacket "github.com/neur0map/prowl/internal/context"
	"github.com/neur0map/prowl/internal/query"
	"github.com/neur0map/prowl/internal/store"
	"github.com/neur0map/prowl/internal/workspace"
)

func connectBrainMCP(t *testing.T, ctx context.Context, options ServerOptions) *sdk.ClientSession {
	t.Helper()
	server := NewServerWithOptions(nil, nil, "test", nil, nil, nil, options)
	serverTransport, clientTransport := sdk.NewInMemoryTransports()
	runCtx, cancel := context.WithCancel(ctx)
	t.Cleanup(cancel)
	go func() { _ = server.Run(runCtx, serverTransport) }()
	client := sdk.NewClient(&sdk.Implementation{Name: "lazy-brain-test", Version: "1"}, nil)
	session, err := client.Connect(runCtx, clientTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

func callBrainMCP(t *testing.T, session *sdk.ClientSession, name string, args any, out any) *sdk.CallToolResult {
	t.Helper()
	result, err := session.CallTool(context.Background(), &sdk.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatal(err)
	}
	if result.IsError {
		raw, _ := json.Marshal(result)
		t.Fatalf("%s: %s", name, raw)
	}
	if out != nil {
		raw, err := json.Marshal(result.StructuredContent)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, out); err != nil {
			t.Fatal(err)
		}
	}
	return result
}

func TestMemoryOnlyTransportNeverStartsSource(t *testing.T) {
	t.Setenv("PROWL_BRAIN_HOME", t.TempDir())
	t.Setenv("PROWL_SESSION_ID", "request-default")
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module tiny\n\ngo 1.23\n"), 0600); err != nil {
		t.Fatal(err)
	}
	ws, err := workspace.LocateContext(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := brain.Open(context.Background(), brain.Options{Create: true})
	if err != nil {
		t.Fatal(err)
	}
	defer catalog.Close()
	capabilities, err := capability.BuiltinCatalog()
	if err != nil {
		t.Fatal(err)
	}
	var loads, freshness atomic.Int32
	session := connectBrainMCP(t, context.Background(), ServerOptions{Surface: SurfaceCore, Workspace: ws, Brain: catalog, Capabilities: capabilities,
		BeforeCall: func(context.Context) error { freshness.Add(1); return errors.New("source only") },
		LoadSource: func(context.Context) (SourceServices, error) {
			loads.Add(1)
			return SourceServices{}, errors.New("source must stay unopened")
		},
	})
	tools, err := session.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	for _, tool := range tools.Tools {
		found[tool.Name] = true
	}
	for _, name := range []string{"record_observation", "recall_knowledge", "show_memory", "get_context", "search_capabilities"} {
		if !found[name] {
			t.Fatalf("missing tool %s", name)
		}
	}
	if _, err := session.ListResources(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := session.ListPrompts(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	callBrainMCP(t, session, "search_capabilities", map[string]any{"query": "context"}, nil)
	var observation observationOut
	callBrainMCP(t, session, "record_observation", map[string]any{"v": 1, "kind": "correction", "origin": "user", "topic": "tiny build", "summary": "Use sqlite_fts5 for tiny builds.", "producer_id": "test", "event_id": "tiny-observation"}, &observation)
	if len(observation.Refs) != 1 {
		t.Fatalf("observation receipt: %+v", observation)
	}
	var recalled memoryRecallOut
	result := callBrainMCP(t, session, "recall_knowledge", map[string]any{"query": "sqlite", "response_bytes": 3000}, &recalled)
	raw, _ := json.Marshal(result)
	if len(raw) > 3000 || len(recalled.Memories) != 1 || recalled.Memories[0].Ref != observation.Refs[0] {
		t.Fatalf("recall: bytes=%d %+v", len(raw), recalled)
	}
	var shown memoryWindow
	result = callBrainMCP(t, session, "show_memory", map[string]any{"ref": observation.Refs[0], "bytes": 17, "response_bytes": 2000}, &shown)
	raw, _ = json.Marshal(result)
	if len(raw) > 2000 || shown.Hash == "" || shown.Complete || shown.NextOffset != len(shown.Text) || len(shown.Omissions) == 0 {
		t.Fatalf("window: bytes=%d %+v", len(raw), shown)
	}
	callBrainMCP(t, session, "get_context", map[string]any{"ids": observation.Refs, "response_bytes": 4000}, nil)
	callBrainMCP(t, session, "batch_context", map[string]any{"requests": []map[string]any{{"ids": observation.Refs}}, "response_bytes": 5000}, nil)
	if loads.Load() != 0 || freshness.Load() != 0 {
		t.Fatalf("memory started source: loads=%d before=%d", loads.Load(), freshness.Load())
	}
	if _, err := os.Stat(ws.DB); !os.IsNotExist(err) {
		t.Fatalf("memory-only source DB exists or unexpected stat: %v", err)
	}
	// A question or any mixed source ID must not silently use memory-only service.
	for _, args := range []map[string]any{{"query": "tiny"}, {"query": "sqlite"}} {
		denied, err := session.CallTool(context.Background(), &sdk.CallToolParams{Name: "search_context", Arguments: args})
		if err != nil || !denied.IsError {
			t.Fatalf("source request bypassed loader: %+v %v", denied, err)
		}
	}
	mixed, err := session.CallTool(context.Background(), &sdk.CallToolParams{Name: "get_context", Arguments: map[string]any{"ids": []string{observation.Refs[0], "symbol:1"}}})
	if err != nil || !mixed.IsError || loads.Load() != 3 {
		t.Fatalf("mixed IDs bypassed loader: %+v %v loads=%d", mixed, err, loads.Load())
	}
}

func TestSourceTransportInitializesOnceAndChecksEveryCall(t *testing.T) {
	database, err := store.Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	var loads, calls atomic.Int32
	entered, release := make(chan struct{}), make(chan struct{})
	session := connectBrainMCP(t, context.Background(), ServerOptions{Surface: SurfaceAll, LoadSource: func(ctx context.Context) (SourceServices, error) {
		if loads.Add(1) == 1 {
			close(entered)
		}
		select {
		case <-ctx.Done():
			return SourceServices{}, ctx.Err()
		case <-release:
		}
		return SourceServices{Query: query.New(database), Store: database, BeforeCall: func(context.Context) error { calls.Add(1); return errors.New("refresh rejected") }}, nil
	}})
	var wg sync.WaitGroup
	errs := make(chan error, 12)
	for range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			result, err := session.CallTool(context.Background(), &sdk.CallToolParams{Name: "status", Arguments: map[string]any{}})
			if err != nil {
				errs <- err
			} else if !result.IsError {
				errs <- errors.New("source freshness rejection bypassed")
			}
		}()
	}
	<-entered
	close(release)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	if loads.Load() != 1 || calls.Load() != 12 {
		t.Fatalf("loads=%d per-call freshness=%d", loads.Load(), calls.Load())
	}
	// Exercise every source descriptor with schema-valid inputs while freshness
	// rejects before their implementation, including context, artifacts and graph.
	inputs := map[string]map[string]any{
		"find_symbol": {"name": "x"}, "find_references": {"symbol": "x"}, "find_callers": {"path": "x"}, "find_callees": {"path": "x"}, "file_relations": {"path": "x"}, "blast_radius": {"path": "x"}, "entrypoints_for": {"path": "x"}, "tests_for": {"path": "x"}, "similar_code": {"query": "x"}, "smart_search": {"query": "x"}, "search_docs": {"query": "x"}, "architecture_violations": {}, "repo_hotspots": {}, "status": {}, "overview": {}, "clusters": {}, "reindex": {}, "doctor": {}, "investigate_wip": {}, "sketch_ui": {"target": "x"},
		"search_context": {"query": "x"}, "find": {"name": "x"}, "get_context": {"ids": []string{"symbol:1"}}, "analyze_change": {"path": "x"}, "propose_knowledge_change": {"target": "x", "body": "x"}, "validate_knowledge": {}, "read_symbol": {"symbol": "x"}, "span": {"symbol": "x"}, "history": {"symbol": "x"}, "outline": {"path": "x"}, "batch_context": {"requests": []map[string]any{{"question": "x"}}}, "output_context": {"query": "x"}, "traverse_graph": {"path": "x"}, "orient_project": {},
	}
	for name, args := range inputs {
		before := calls.Load()
		result, err := session.CallTool(context.Background(), &sdk.CallToolParams{Name: name, Arguments: args})
		if err != nil || !result.IsError || calls.Load() != before+1 {
			t.Errorf("%s bypassed BeforeCall: result=%+v err=%v count=%d", name, result, err, calls.Load()-before)
		}
	}
}

func TestCanceledSourceInitializationAndWaitingCallsRetry(t *testing.T) {
	var loads atomic.Int32
	firstStarted := make(chan struct{})
	h := &handlers{source: &sourceState{load: func(ctx context.Context) (SourceServices, error) {
		if loads.Add(1) == 1 {
			close(firstStarted)
			<-ctx.Done()
			return SourceServices{}, ctx.Err()
		}
		return SourceServices{BeforeCall: func(context.Context) error { return errors.New("published retry") }}, nil
	}}}
	firstCtx, cancel := context.WithCancel(context.Background())
	first := make(chan error, 1)
	go func() { _, err := h.sourceForCall(firstCtx); first <- err }()
	<-firstStarted
	waitingCtx, cancelWaiting := context.WithCancel(context.Background())
	cancelWaiting()
	if _, err := h.sourceForCall(waitingCtx); !errors.Is(err, context.Canceled) {
		t.Fatalf("waiter cancellation: %v", err)
	}
	cancel()
	if err := <-first; !errors.Is(err, context.Canceled) {
		t.Fatalf("first cancellation: %v", err)
	}
	ctx, stop := context.WithTimeout(context.Background(), time.Second)
	defer stop()
	if _, err := h.sourceForCall(ctx); err == nil || !strings.Contains(err.Error(), "published retry") {
		t.Fatalf("retry did not publish services: %v", err)
	}
	if loads.Load() != 2 {
		t.Fatalf("startup attempts=%d", loads.Load())
	}
}

func TestLazySourceRetainsPublishedGenerationAndReadGuard(t *testing.T) {
	database, err := store.Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	var reads atomic.Int32
	guard := func(context.Context) (func(), error) { reads.Add(1); return func() {}, nil }
	service := &contextpacket.Service{Store: database, Root: t.TempDir(), RequirePublished: true, ReadGuard: guard}
	session := connectBrainMCP(t, context.Background(), ServerOptions{Surface: SurfaceCore, LoadSource: func(context.Context) (SourceServices, error) {
		return SourceServices{Query: query.New(database).WithReadGuard(guard), Store: database, Context: service}, nil
	}})
	result, err := session.CallTool(context.Background(), &sdk.CallToolParams{Name: "search_context", Arguments: map[string]any{"query": "not published"}})
	if err != nil || !result.IsError || reads.Load() != 1 {
		t.Fatalf("unpublished source escaped guard: %+v %v reads=%d", result, err, reads.Load())
	}
	if err := database.SetMeta("index_state", "complete"); err != nil {
		t.Fatal(err)
	}
	callBrainMCP(t, session, "search_context", map[string]any{"query": "published empty source"}, nil)
	if err := database.SetMeta("index_state", "updating"); err != nil {
		t.Fatal(err)
	}
	result, err = session.CallTool(context.Background(), &sdk.CallToolParams{Name: "search_context", Arguments: map[string]any{"query": "mutation failed"}})
	if err != nil || !result.IsError || reads.Load() != 3 {
		t.Fatalf("source mutation escaped publication guard: %+v %v reads=%d", result, err, reads.Load())
	}
}

func TestSourceTransportCanceledInitializerRetries(t *testing.T) {
	var attempts atomic.Int32
	started, stopped := make(chan struct{}), make(chan struct{})
	session := connectBrainMCP(t, context.Background(), ServerOptions{Surface: SurfaceLegacy, LoadSource: func(ctx context.Context) (SourceServices, error) {
		if attempts.Add(1) == 1 {
			close(started)
			<-ctx.Done()
			close(stopped)
			return SourceServices{}, ctx.Err()
		}
		return SourceServices{BeforeCall: func(context.Context) error { return errors.New("fresh retry services") }}, nil
	}})
	ctx, cancel := context.WithCancel(context.Background())
	finished := make(chan error, 1)
	go func() {
		_, err := session.CallTool(ctx, &sdk.CallToolParams{Name: "status", Arguments: map[string]any{}})
		finished <- err
	}()
	<-started
	cancel()
	if err := <-finished; err == nil {
		t.Fatal("canceled transport request succeeded")
	}
	<-stopped
	result, err := session.CallTool(context.Background(), &sdk.CallToolParams{Name: "status", Arguments: map[string]any{}})
	raw, _ := json.Marshal(result)
	if err != nil || !result.IsError || attempts.Load() != 2 || !strings.Contains(string(raw), "fresh retry services") {
		t.Fatalf("retry retained canceled initialization: result=%s err=%v attempts=%d", raw, err, attempts.Load())
	}
}
