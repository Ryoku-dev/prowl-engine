package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/neur0map/prowl/internal/application"
	"github.com/neur0map/prowl/internal/capability"
	"github.com/neur0map/prowl/internal/research"
	"github.com/neur0map/prowl/internal/workspace"
)

func nativeTestEnvironment(t *testing.T) {
	t.Helper()
	for _, key := range []string{"HOME", "PROWL_BRAIN_HOME", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME"} {
		t.Setenv(key, t.TempDir())
	}
	t.Setenv("PROWL_SESSION_ID", "")
	t.Setenv("PROWL_LEARNING", "on")
}

func TestResearchSurfaceDiscoveryAndNativeCallsNeverStartSource(t *testing.T) {
	nativeTestEnvironment(t)
	catalog, err := capability.BuiltinCatalog()
	if err != nil {
		t.Fatal(err)
	}
	var loads, freshness, boundaries atomic.Int32
	options := ServerOptions{Surface: SurfaceResearch, NativeStart: t.TempDir(), Capabilities: catalog,
		LoadSource: func(context.Context) (SourceServices, error) {
			loads.Add(1)
			return SourceServices{}, errors.New("unexpected source startup")
		},
		BeforeCall: func(context.Context) error { freshness.Add(1); return errors.New("unexpected source freshness") },
		Native: NativeOptions{ChromiumExecutable: filepath.Join(t.TempDir(), "missing-browser"), RequestContext: func(ctx context.Context) (context.Context, error) {
			boundaries.Add(1)
			return application.WithSession(ctx, "host-task"), nil
		}},
	}
	session := connectBrainMCP(t, context.Background(), options)
	listed, err := session.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range listed.Tools {
		if tool.Name == "find_symbol" || tool.Name == "search_context" {
			t.Fatalf("source tool leaked onto research surface: %s", tool.Name)
		}
	}
	callBrainMCP(t, session, "search_capabilities", map[string]any{"query": "browser"}, nil)
	if boundaries.Load() != 0 {
		t.Fatal("tool discovery invoked request work")
	}
	var out struct {
		Result application.BrowserResult `json:"result"`
	}
	callBrainMCP(t, session, "browser", map[string]any{"operation": "capabilities", "session": "host-task"}, &out)
	if out.Result.Capability.Available || out.Result.Capability.Backend != "chromium" {
		t.Fatalf("capability = %+v", out.Result.Capability)
	}
	for _, requested := range []string{"", "other-task"} {
		denied, err := session.CallTool(context.Background(), &sdk.CallToolParams{Name: "browser", Arguments: map[string]any{"operation": "capabilities", "session": requested}})
		if err == nil && !denied.IsError {
			t.Fatalf("host session replaced by %q", requested)
		}
	}
	if loads.Load() != 0 || freshness.Load() != 0 {
		t.Fatalf("native request started source: loads=%d freshness=%d", loads.Load(), freshness.Load())
	}
}

func TestNativeMCPResultBoundsBothProjectionsAndImage(t *testing.T) {
	value := []string{strings.Repeat("<escaped>\\\"\n☃", 40)}
	png := bytes.Repeat([]byte{0, 255, 17, 99}, 256)
	result, _, err := nativeMCPResult(value, png, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := nativeMCPResult(value, png, len(raw)-1); err == nil {
		t.Fatal("accepted an over-budget complete result")
	}
	exact, _, err := nativeMCPResult(value, png, len(raw))
	if err != nil {
		t.Fatal(err)
	}
	image, ok := exact.Content[len(exact.Content)-1].(*sdk.ImageContent)
	if !ok || !bytes.Equal(image.Data, png) || image.MIMEType != "image/png" {
		t.Fatalf("PNG content changed: %T", exact.Content[len(exact.Content)-1])
	}
	withoutImage, _, err := nativeMCPResult(value, nil, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	textBody, _ := json.Marshal(withoutImage)
	if _, _, err := nativeMCPResult(value, png, len(textBody)); err == nil {
		t.Fatal("image bytes escaped the response budget")
	}
	if len(exact.Content) < 2 || exact.StructuredContent == nil {
		t.Fatal("lost compatibility text or structured content")
	}
}

func TestNativeHostOptInsCannotBeGrantedByToolArguments(t *testing.T) {
	nativeTestEnvironment(t)
	var boundaries int
	h := &handlers{nativeStart: t.TempDir(), native: NativeOptions{RequestContext: func(ctx context.Context) (context.Context, error) { boundaries++; return ctx, nil }}}
	calls := []func() error{
		func() error {
			_, _, err := h.nativeResearch(context.Background(), nil, nativeResearchIn{Operation: "fetch", URL: "http://127.0.0.1/", AllowPrivate: true})
			return err
		},
		func() error {
			_, _, err := h.nativeResearch(context.Background(), nil, nativeResearchIn{Operation: "search", Provider: "brave", Query: "public documentation"})
			return err
		},
		func() error {
			_, _, err := h.nativeBrowser(context.Background(), nil, nativeBrowserIn{Operation: "read", URL: "https://example.com", AllowStateChanges: true})
			return err
		},
		func() error {
			_, _, err := h.nativeBrowser(context.Background(), nil, nativeBrowserIn{Operation: "capabilities", Backend: "obscura"})
			return err
		},
		func() error {
			_, _, err := h.nativeExplore(context.Background(), nil, nativeExploreIn{Operation: "open", URL: "file:///private/repository", Transport: "local"})
			return err
		},
		func() error {
			_, _, err := h.nativeExplore(context.Background(), nil, nativeExploreIn{Operation: "open", URL: "ssh://host/repository", Transport: "ssh"})
			return err
		},
		func() error {
			_, _, err := h.nativeExplore(context.Background(), nil, nativeExploreIn{Operation: "index", URL: "https://example.com/repository"})
			return err
		},
		func() error {
			_, _, err := h.nativeGit(context.Background(), nil, nativeGitIn{Operation: "checkout"})
			return err
		},
	}
	for i, call := range calls {
		if err := call(); err == nil {
			t.Fatalf("unauthorized operation %d admitted", i)
		}
	}
	if boundaries != 0 {
		t.Fatal("unauthorized arguments reached application boundary")
	}
	// Empty transport must be pinned to HTTPS, not inferred from a local URL.
	if _, _, err := h.nativeExplore(context.Background(), nil, nativeExploreIn{Operation: "open", URL: t.TempDir(), NoRetain: true}); err == nil {
		t.Fatal("default transport admitted a local path")
	}
}

func TestResearchMCPExactSessionRecoveryAndClear(t *testing.T) {
	nativeTestEnvironment(t)
	t.Setenv("PROWL_SESSION_ID", "unrelated-default")
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module researchfixture\n\ngo 1.23\n"), 0600); err != nil {
		t.Fatal(err)
	}
	ws, err := workspace.LocateContext(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	var loads atomic.Int32
	session := connectBrainMCP(t, context.Background(), ServerOptions{Surface: SurfaceResearch, Workspace: ws, Root: root, LoadSource: func(context.Context) (SourceServices, error) {
		loads.Add(1)
		return SourceServices{}, errors.New("unexpected source")
	}})
	ingest := func(scope, marker string) research.Record {
		var out struct {
			Result []research.Record `json:"result"`
		}
		callBrainMCP(t, session, "research", map[string]any{"operation": "ingest", "session": scope, "provider": "host-fixture", "results": []map[string]string{{"url": "https://example.com/" + marker, "title": "Fixture", "snippet": "scope needle " + marker}}}, &out)
		if len(out.Result) != 1 {
			t.Fatalf("ingest = %+v", out)
		}
		return out.Result[0]
	}
	alpha := ingest("alpha-task", "alpha")
	project := ingest("", "project")
	for _, tc := range []struct {
		session string
		want    string
	}{{"alpha-task", "alpha"}, {"", "project"}, {"beta-task", ""}, {"unrelated-default", ""}} {
		var out struct {
			Result research.SearchResult `json:"result"`
		}
		callBrainMCP(t, session, "research", map[string]any{"operation": "recall", "session": tc.session, "query": "needle"}, &out)
		if tc.want == "" {
			if len(out.Result.Hits) != 0 {
				t.Fatalf("session %q leaked %+v", tc.session, out.Result.Hits)
			}
			continue
		}
		if len(out.Result.Hits) != 1 || !strings.Contains(out.Result.Hits[0].Snippet, tc.want) {
			t.Fatalf("session %q = %+v", tc.session, out.Result.Hits)
		}
	}
	denied, err := session.CallTool(context.Background(), &sdk.CallToolParams{Name: "research", Arguments: map[string]any{"operation": "show", "session": "beta-task", "id": alpha.Ref}})
	if err == nil && !denied.IsError {
		t.Fatal("qualified ref bypassed exact session")
	}
	var recovered struct {
		Result struct {
			research.Window
			Text string `json:"text"`
		} `json:"result"`
	}
	result := callBrainMCP(t, session, "research", map[string]any{"operation": "show", "session": "alpha-task", "id": alpha.Ref, "hash": alpha.TextHash, "offset": 14, "limit": 6, "response_bytes": 8192}, &recovered)
	if recovered.Result.Text != "needle" || recovered.Result.Hash != alpha.TextHash || recovered.Result.Offset != 14 || recovered.Result.NextOffset != 20 || recovered.Result.Complete {
		t.Fatalf("recovery = %+v", recovered.Result)
	}
	wire, err := json.Marshal(result)
	if err != nil || len(wire) > 8192 {
		t.Fatalf("complete SDK body bytes=%d err=%v", len(wire), err)
	}
	denied, err = session.CallTool(context.Background(), &sdk.CallToolParams{Name: "research", Arguments: map[string]any{"operation": "show", "session": "alpha-task", "id": alpha.Ref, "hash": strings.Repeat("0", 64), "offset": 14, "limit": 6}})
	if err == nil && !denied.IsError {
		t.Fatal("mismatched recovery hash returned evidence")
	}
	callBrainMCP(t, session, "research", map[string]any{"operation": "clear", "session": "alpha-task"}, nil)
	denied, err = session.CallTool(context.Background(), &sdk.CallToolParams{Name: "research", Arguments: map[string]any{"operation": "show", "session": "alpha-task", "id": alpha.Ref}})
	if err == nil && !denied.IsError {
		t.Fatal("clear left alpha evidence accessible")
	}
	callBrainMCP(t, session, "research", map[string]any{"operation": "show", "session": "", "id": project.Ref}, nil)
	if loads.Load() != 0 {
		t.Fatal("research started source")
	}
}
