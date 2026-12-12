package mcp

import (
	"context"
	"encoding/json"
	"fmt"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/neur0map/prowl/internal/application"
	"github.com/neur0map/prowl/internal/brain"
	"github.com/neur0map/prowl/internal/browser"
	"github.com/neur0map/prowl/internal/research"
)

// NativeOptions contains host authorization, never tool-supplied authority.
// RequestContext may bind an exact host session without initializing source.
// A requested opt-in still requires its corresponding host authorization.
type NativeOptions struct {
	AllowPrivate           bool
	AllowStateChanges      bool
	AllowProviderSearch    bool
	AllowLocalRepositories bool
	AllowSSH               bool
	AllowIndex             bool
	SearXNGEndpoint        string
	ChromiumExecutable     string
	ObscuraExecutable      string
	RequestContext         func(context.Context) (context.Context, error)
}

type nativeScope struct {
	Session       *string `json:"session,omitempty" jsonschema:"exact host session; cannot replace a pinned session"`
	ResponseBytes int     `json:"response_bytes,omitempty" jsonschema:"complete MCP body limit including text, structured content and image; default 65536, range 512..1048576"`
}

type nativeExploreIn struct {
	nativeScope
	Operation    string   `json:"operation" jsonschema:"open, tree, find, read, search, refs, log, or explicit index"`
	URL          string   `json:"url"`
	Ref          string   `json:"ref,omitempty"`
	Transport    string   `json:"transport,omitempty" jsonschema:"https (default), ssh or local; ssh and local require host authorization"`
	Path         string   `json:"path,omitempty"`
	Paths        []string `json:"paths,omitempty"`
	Pattern      string   `json:"pattern,omitempty"`
	Query        string   `json:"query,omitempty"`
	Next         string   `json:"next,omitempty"`
	Hash         string   `json:"hash,omitempty"`
	Prefix       string   `json:"prefix,omitempty"`
	Question     string   `json:"question,omitempty"`
	Recursive    bool     `json:"recursive,omitempty"`
	Regex        bool     `json:"regex,omitempty"`
	IgnoreCase   bool     `json:"ignore_case,omitempty"`
	Full         bool     `json:"full,omitempty"`
	NoRetain     bool     `json:"no_retain,omitempty"`
	Limit        int      `json:"limit,omitempty"`
	StartLine    int      `json:"start_line,omitempty"`
	EndLine      int      `json:"end_line,omitempty"`
	BudgetTokens int      `json:"budget_tokens,omitempty"`
	MaxWireBytes int64    `json:"max_wire_bytes,omitempty"`
}

type nativeGitIn struct {
	nativeScope
	Operation string   `json:"operation" jsonschema:"inspect, history, search, read, blame, or compare"`
	Ref       string   `json:"ref,omitempty"`
	Base      string   `json:"base,omitempty"`
	Path      string   `json:"path,omitempty"`
	Paths     []string `json:"paths,omitempty"`
	Symbol    string   `json:"symbol,omitempty"`
	Pattern   string   `json:"pattern,omitempty"`
	Regex     bool     `json:"regex,omitempty"`
	Limit     int      `json:"limit,omitempty"`
	StartLine int      `json:"start_line,omitempty"`
	EndLine   int      `json:"end_line,omitempty"`
}

type nativeResearchIn struct {
	nativeScope
	Operation      string                    `json:"operation" jsonschema:"fetch, search, ingest, recall, list, show, maintain, forget, clear, or corroborate"`
	URL            string                    `json:"url,omitempty"`
	Provider       string                    `json:"provider,omitempty" jsonschema:"search: brave or searxng; ingest: explicit host provider name"`
	Query          string                    `json:"query,omitempty"`
	ID             string                    `json:"id,omitempty"`
	IDs            []string                  `json:"ids,omitempty"`
	Hash           string                    `json:"hash,omitempty"`
	Representation string                    `json:"representation,omitempty"`
	Limit          int                       `json:"limit,omitempty"`
	Offset         int                       `json:"offset,omitempty"`
	NoRetain       bool                      `json:"no_retain,omitempty"`
	AllowPrivate   bool                      `json:"allow_private,omitempty"`
	Results        []research.ProviderResult `json:"results,omitempty"`
	Summary        string                    `json:"summary,omitempty"`
	Evidence       research.PositiveEvidence `json:"evidence,omitempty"`
}

type nativeBrowserIn struct {
	nativeScope
	Operation         string           `json:"operation" jsonschema:"capabilities or read; read supports typed bounded actions"`
	URL               string           `json:"url,omitempty"`
	Backend           string           `json:"backend,omitempty" jsonschema:"chromium (default) or host-configured obscura"`
	AllowPrivate      bool             `json:"allow_private,omitempty"`
	AllowStateChanges bool             `json:"allow_state_changes,omitempty"`
	Accessibility     bool             `json:"accessibility,omitempty"`
	Screenshot        bool             `json:"screenshot,omitempty"`
	NoRetain          bool             `json:"no_retain,omitempty"`
	Actions           []browser.Action `json:"actions,omitempty"`
	TimeoutMS         int              `json:"timeout_ms,omitempty"`
}

func registerResearchTools(server *sdk.Server, h *handlers) {
	openWorld, destructive := true, true
	annotations := func(title string, readOnly bool) *sdk.ToolAnnotations {
		return &sdk.ToolAnnotations{Title: title, ReadOnlyHint: readOnly, OpenWorldHint: &openWorld, DestructiveHint: &destructive}
	}
	sdk.AddTool(server, leanTool(&sdk.Tool{Name: "explore_repository", Description: "Explore immutable remote Git evidence without source startup. Indexing is explicit and host-authorized. Results describe actual coverage, hashes and continuations. Local/SSH transport requires host opt-in; no caller credentials or shell commands.", Annotations: annotations("Explore repository", false)}), h.nativeExplore)
	sdk.AddTool(server, leanTool(&sdk.Tool{Name: "inspect_git", Description: "Read local pinned Git evidence, history, search, blame and compare without source/model startup or network. Never changes repository state.", Annotations: readOnlyAnnotations("Inspect Git evidence")}), h.nativeGit)
	sdk.AddTool(server, leanTool(&sdk.Tool{Name: "research", Description: "Scoped external-untrusted research: explicit fetch/search, host-result ingest, bounded recall/recovery, deletion and positive-evidence corroboration. Providers and private hosts require host authorization. No source/model startup or accepted-policy writes. show supports exact hash/offset recovery.", Annotations: annotations("Scoped research", false)}), h.nativeResearch)
	sdk.AddTool(server, leanTool(&sdk.Tool{Name: "browser", Description: "Discover browser capabilities without starting it, or read an isolated page with typed actions. No arbitrary JavaScript, executable, profile, credentials or user-tab access. Private hosts and mutations need both request and host opt-in. Optional PNG is separately encoded and included in the complete response bound.", Annotations: annotations("Isolated browser", false)}), h.nativeBrowser)
}

func nativeBudget(bytes int) (int, error) {
	if bytes == 0 {
		return 65536, nil
	}
	if bytes < 512 || bytes > 1<<20 {
		return 0, fmt.Errorf("response_bytes must be between 512 and 1048576")
	}
	return bytes, nil
}

// No source tracking, freshness callback, model, or index is touched here.
func (h *handlers) nativeContext(ctx context.Context, in nativeScope) (context.Context, string, error) {
	if h.native.RequestContext != nil {
		var err error
		ctx, err = h.native.RequestContext(ctx)
		if err != nil {
			return nil, "", err
		}
	}
	if pinned, ok := brain.SessionFromContext(ctx); ok && in.Session != nil && *in.Session != pinned {
		return nil, "", fmt.Errorf("requested session does not match the host session")
	}
	if in.Session != nil {
		ctx = application.WithSession(ctx, *in.Session)
	} else {
		ctx = application.WithSession(ctx, application.SessionID(ctx))
	}
	start := h.nativeStart
	if start == "" {
		start = h.root
	}
	if start == "" {
		start = "."
	}
	if h.workspace != nil {
		current, err := application.ResolveBrainWorkspace(ctx, start)
		if err != nil {
			return nil, "", err
		}
		if current.ProjectID != h.workspace.ProjectID || current.WorktreeID != h.workspace.WorktreeID {
			return nil, "", fmt.Errorf("workspace owner changed; restart the server")
		}
	}
	return ctx, start, nil
}

type nativeOutput struct {
	Result any `json:"result"`
}

// Return the complete result or an explicit budget error, never a partial value
// disguised as complete. Domain-level limits/windows preserve exact recovery.
func nativeMCPResult(value any, png []byte, bytes int) (*sdk.CallToolResult, any, error) {
	out := nativeOutput{Result: value}
	result := structuredMCPResult(out)
	if len(png) != 0 {
		result.Content = append(result.Content, &sdk.ImageContent{Data: png, MIMEType: "image/png"})
	}
	raw, err := json.Marshal(result)
	if err != nil {
		return nil, nil, err
	}
	if len(raw) > bytes {
		return nil, nil, fmt.Errorf("complete response exceeds response_bytes; increase the budget, reduce the operation limit, or request a smaller recovery window")
	}
	return result, out, nil
}

func (h *handlers) nativeExplore(ctx context.Context, _ *sdk.CallToolRequest, in nativeExploreIn) (*sdk.CallToolResult, any, error) {
	budget, err := nativeBudget(in.ResponseBytes)
	if err != nil {
		return nil, nil, err
	}
	switch in.Operation {
	case "open", "tree", "find", "read", "search", "refs", "log":
	case "index":
		if !h.native.AllowIndex {
			return nil, nil, fmt.Errorf("remote indexing requires host authorization")
		}
	default:
		return nil, nil, fmt.Errorf("unsupported explore operation")
	}
	switch in.Transport {
	case "", "https":
	case "ssh":
		if !h.native.AllowSSH {
			return nil, nil, fmt.Errorf("SSH transport requires host authorization")
		}
	case "local":
		if !h.native.AllowLocalRepositories {
			return nil, nil, fmt.Errorf("local transport requires host authorization")
		}
	default:
		return nil, nil, fmt.Errorf("unsupported repository transport")
	}
	ctx, start, err := h.nativeContext(ctx, in.nativeScope)
	if err != nil {
		return nil, nil, err
	}
	transport := in.Transport
	if transport == "" {
		transport = "https"
	}
	value, err := application.ExploreRemote(ctx, start, application.ExploreRequest{Operation: in.Operation, URL: in.URL, Ref: in.Ref, Transport: transport, Path: in.Path, Paths: in.Paths, Pattern: in.Pattern, Query: in.Query, Next: in.Next, Hash: in.Hash, Prefix: in.Prefix, Question: in.Question, Recursive: in.Recursive, Regex: in.Regex, IgnoreCase: in.IgnoreCase, Full: in.Full, NoRetain: in.NoRetain, Limit: in.Limit, StartLine: in.StartLine, EndLine: in.EndLine, BudgetTokens: in.BudgetTokens, MaxWireBytes: in.MaxWireBytes})
	if err != nil {
		return nil, nil, err
	}
	return nativeMCPResult(value, nil, budget)
}

func (h *handlers) nativeGit(ctx context.Context, _ *sdk.CallToolRequest, in nativeGitIn) (*sdk.CallToolResult, any, error) {
	budget, err := nativeBudget(in.ResponseBytes)
	if err != nil {
		return nil, nil, err
	}
	switch in.Operation {
	case "inspect", "history", "search", "read", "blame", "compare":
	default:
		return nil, nil, fmt.Errorf("unsupported Git operation")
	}
	ctx, start, err := h.nativeContext(ctx, in.nativeScope)
	if err != nil {
		return nil, nil, err
	}
	value, err := application.RunGitEvidence(ctx, start, application.GitRequest{Operation: in.Operation, Ref: in.Ref, Base: in.Base, Path: in.Path, Paths: in.Paths, Symbol: in.Symbol, Pattern: in.Pattern, Regex: in.Regex, Limit: in.Limit, StartLine: in.StartLine, EndLine: in.EndLine})
	if err != nil {
		return nil, nil, err
	}
	return nativeMCPResult(value, nil, budget)
}

func (h *handlers) nativeResearch(ctx context.Context, _ *sdk.CallToolRequest, in nativeResearchIn) (*sdk.CallToolResult, any, error) {
	budget, err := nativeBudget(in.ResponseBytes)
	if err != nil {
		return nil, nil, err
	}
	switch in.Operation {
	case "fetch", "ingest", "recall", "list", "show", "maintain", "forget", "clear", "corroborate":
	case "search":
		if !h.native.AllowProviderSearch {
			return nil, nil, fmt.Errorf("provider search requires host authorization")
		}
		if in.Provider != "brave" && in.Provider != "searxng" {
			return nil, nil, fmt.Errorf("unsupported search provider")
		}
		if in.Provider == "searxng" && h.native.SearXNGEndpoint == "" {
			return nil, nil, fmt.Errorf("SearXNG requires a host-configured endpoint")
		}
	default:
		return nil, nil, fmt.Errorf("unsupported research operation")
	}
	if in.AllowPrivate && !h.native.AllowPrivate {
		return nil, nil, fmt.Errorf("private network access requires host authorization")
	}
	ctx, start, err := h.nativeContext(ctx, in.nativeScope)
	if err != nil {
		return nil, nil, err
	}
	endpoint := ""
	if in.Operation == "search" && in.Provider == "searxng" {
		endpoint = h.native.SearXNGEndpoint
	}
	value, err := application.RunResearch(ctx, start, application.ResearchRequest{Operation: in.Operation, URL: in.URL, Provider: in.Provider, Endpoint: endpoint, Query: in.Query, ID: in.ID, IDs: in.IDs, Hash: in.Hash, Representation: in.Representation, Limit: in.Limit, Offset: in.Offset, ResponseBytes: budget, NoRetain: in.NoRetain, AllowPrivate: in.AllowPrivate, Results: in.Results, Summary: in.Summary, Evidence: in.Evidence})
	if err != nil {
		return nil, nil, err
	}
	return nativeMCPResult(value, nil, budget)
}

func (h *handlers) nativeBrowser(ctx context.Context, _ *sdk.CallToolRequest, in nativeBrowserIn) (*sdk.CallToolResult, any, error) {
	budget, err := nativeBudget(in.ResponseBytes)
	if err != nil {
		return nil, nil, err
	}
	if in.Operation != "capabilities" && in.Operation != "read" {
		return nil, nil, fmt.Errorf("unsupported browser operation")
	}
	if in.AllowPrivate && !h.native.AllowPrivate {
		return nil, nil, fmt.Errorf("private network access requires host authorization")
	}
	if in.AllowStateChanges && !h.native.AllowStateChanges {
		return nil, nil, fmt.Errorf("browser mutations require host authorization")
	}
	executable := h.native.ChromiumExecutable
	switch in.Backend {
	case "", "chromium":
	case "obscura":
		executable = h.native.ObscuraExecutable
		if executable == "" {
			return nil, nil, fmt.Errorf("Obscura requires a host-configured executable")
		}
	default:
		return nil, nil, fmt.Errorf("unsupported browser backend")
	}
	ctx, start, err := h.nativeContext(ctx, in.nativeScope)
	if err != nil {
		return nil, nil, err
	}
	value, err := application.Browse(ctx, start, application.BrowserRequest{Operation: in.Operation, URL: in.URL, Backend: in.Backend, Executable: executable, AllowPrivate: in.AllowPrivate, AllowStateChanges: in.AllowStateChanges, Accessibility: in.Accessibility, Screenshot: in.Screenshot, NoRetain: in.NoRetain, Actions: in.Actions, TimeoutMS: in.TimeoutMS})
	if err != nil {
		return nil, nil, err
	}
	png := value.PNG
	value.PNG = nil
	return nativeMCPResult(value, png, budget)
}
