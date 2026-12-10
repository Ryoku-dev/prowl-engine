package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"unicode/utf8"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/neur0map/prowl/internal/artifact"
	contextpacket "github.com/neur0map/prowl/internal/context"
	"github.com/neur0map/prowl/internal/traverse"
	"github.com/neur0map/prowl/internal/workspace"
)

type batchContextIn struct {
	Requests       []contextpacket.Request `json:"requests"`
	ResponseBytes  int                     `json:"response_bytes,omitempty"`
	ResponseTokens int                     `json:"response_tokens,omitempty"`
	Session        *string                 `json:"session,omitempty"`
}
type outputContextIn struct {
	Query         string `json:"query,omitempty"`
	Handle        string `json:"handle,omitempty"`
	Offset        int    `json:"offset,omitempty"`
	Bytes         int    `json:"bytes,omitempty"`
	Limit         int    `json:"limit,omitempty"`
	ResponseBytes int    `json:"response_bytes,omitempty"`
}
type outputContextOut struct {
	Outputs []artifact.View `json:"outputs"`
}
type traversalIn struct {
	traverse.Request
	ResponseBytes int `json:"response_bytes,omitempty"`
}
type orientationIn struct {
	traverse.OrientRequest
	ResponseBytes int `json:"response_bytes,omitempty"`
}

func registerAgentTools(server *sdk.Server, h *handlers) {
	sdk.AddTool(server, leanTool(&sdk.Tool{Name: "batch_context", Description: "Read 1 to 16 context questions or pinned IDs in one source generation with one shared complete-response budget. Duplicate evidence becomes explicit references. No commands are executed.", Annotations: readOnlyAnnotations("Batch context")}), tracked(h, (*handlers).batchContext))
	registerMemoryTools(server, h)
	sdk.AddTool(server, leanTool(&sdk.Tool{Name: "output_context", Description: "Search retained tool output with query, or recover a UTF-8 byte window with handle. Handles are project-scoped and expire. Retention redacts known secret patterns; it is not a credential vault.", Annotations: readOnlyAnnotations("Recover tool output")}), tracked(h, (*handlers).outputContext))
	sdk.AddTool(server, leanTool(&sdk.Tool{Name: "traverse_graph", Description: "Follow bounded typed static relationships from an indexed relative file path. Includes exact relationship lines and provenance. Unresolved edges are never followed; package fanout is not a proven symbol call.", Annotations: readOnlyAnnotations("Traverse relationships")}), tracked(h, (*handlers).traverseGraph))
	sdk.AddTool(server, leanTool(&sdk.Tool{Name: "orient_project", Description: "Get bounded structural communities, boundaries, central files, and cited definitions, cached by source generation. This is deterministic graph analysis, not an LLM-generated architectural claim. Expand a returned group ID for its members.", Annotations: readOnlyAnnotations("Orient project")}), tracked(h, (*handlers).orientProject))
}

func (h *handlers) localWorkspace(_ context.Context) (*workspace.Workspace, error) {
	if h.workspace == nil {
		return nil, fmt.Errorf("workspace identity unavailable; attach a project and inject its workspace")
	}
	return h.workspace, nil
}

func boundedStructured(value any, bytes int, reduce func() bool) (*sdk.CallToolResult, error) {
	if bytes == 0 {
		bytes = 8192
	}
	if bytes < 0 {
		return nil, fmt.Errorf("response bytes cannot be negative")
	}
	for {
		result := structuredMCPResult(value)
		raw, err := json.Marshal(result)
		if err != nil {
			return nil, err
		}
		if len(raw) <= bytes {
			return result, nil
		}
		if !reduce() {
			return nil, fmt.Errorf("response budget too small: metadata needs %d bytes", len(raw))
		}
	}
}

func (h *handlers) batchContext(ctx context.Context, _ *sdk.CallToolRequest, in batchContextIn) (*sdk.CallToolResult, contextpacket.BatchResult, error) {
	if h.context == nil {
		return nil, contextpacket.BatchResult{}, fmt.Errorf("context service unavailable")
	}
	for i := range in.Requests {
		if in.Requests[i].BudgetBytes == 0 && in.Requests[i].BudgetTokens == 0 && in.Requests[i].Mode != contextpacket.ModeFull {
			in.Requests[i].BudgetTokens = 1800
		}
	}
	ctx = memorySession(ctx, in.Session)
	packets, err := h.context.Batch(ctx, in.Requests)
	if err != nil {
		return nil, contextpacket.BatchResult{}, err
	}
	if in.ResponseBytes == 0 && in.ResponseTokens == 0 {
		in.ResponseBytes = 16384
	}
	result, _, err := contextpacket.EncodeBatch(packets, contextpacket.ResponseBudget{Bytes: in.ResponseBytes, Tokens: in.ResponseTokens}, func(value any) ([]byte, error) { return json.Marshal(structuredMCPResult(value)) })
	if err != nil {
		return nil, contextpacket.BatchResult{}, err
	}
	return structuredMCPResult(result), result, nil
}

func (h *handlers) outputContext(ctx context.Context, _ *sdk.CallToolRequest, in outputContextIn) (*sdk.CallToolResult, outputContextOut, error) {
	if (in.Query == "") == (in.Handle == "") {
		return nil, outputContextOut{}, fmt.Errorf("provide a query or a handle, not both")
	}
	ws, err := h.localWorkspace(ctx)
	if err != nil {
		return nil, outputContextOut{}, err
	}
	engine, err := artifact.ForWorkspace(ctx, h.store, ws)
	if err != nil {
		return nil, outputContextOut{}, err
	}
	out := outputContextOut{}
	if in.Handle != "" {
		view, err := engine.Get(ctx, in.Handle, in.Offset, in.Bytes)
		if err != nil {
			return nil, out, err
		}
		out.Outputs = []artifact.View{view}
	} else {
		out.Outputs, err = engine.Search(ctx, in.Query, in.Limit)
		if err != nil {
			return nil, out, err
		}
	}
	result, err := boundedStructured(&out, in.ResponseBytes, func() bool {
		if len(out.Outputs) == 0 {
			return false
		}
		if in.Handle == "" {
			out.Outputs = out.Outputs[:len(out.Outputs)-1]
			return true
		}
		view := &out.Outputs[0]
		if len(view.Text) == 0 {
			return false
		}
		end := len(view.Text) / 2
		for end > 0 && !utf8.RuneStart(view.Text[end]) {
			end--
		}
		if end == 0 {
			return false
		}
		view.Text = view.Text[:end]
		view.Complete = false
		view.NextOffset = view.Offset + end
		view.Recovery = fmt.Sprintf("prowl artifacts get %s --offset %d --bytes 4096", view.Artifact.ID, view.NextOffset)
		return true
	})
	return result, out, err
}

func (h *handlers) traverseGraph(ctx context.Context, _ *sdk.CallToolRequest, in traversalIn) (*sdk.CallToolResult, traverse.Result, error) {
	service := traverse.Service{Store: h.store}
	if h.context != nil {
		service.ReadGuard = h.context.ReadGuard
	}
	out, err := service.Traverse(ctx, in.Request)
	if err != nil {
		return nil, out, err
	}
	result, err := boundedStructured(&out, in.ResponseBytes, func() bool {
		if len(out.Edges) > 0 {
			out.Edges = out.Edges[:len(out.Edges)-1]
		} else if len(out.Nodes) > 1 {
			out.Nodes = out.Nodes[:len(out.Nodes)-1]
		} else {
			return false
		}
		out.Truncated = true
		out.Limits = []string{"response_bytes"}
		return true
	})
	return result, out, err
}

func (h *handlers) orientProject(ctx context.Context, _ *sdk.CallToolRequest, in orientationIn) (*sdk.CallToolResult, traverse.Orientation, error) {
	service := traverse.Service{Store: h.store}
	if h.context != nil {
		service.ReadGuard = h.context.ReadGuard
	}
	out, err := service.Orient(ctx, in.OrientRequest)
	if err != nil {
		return nil, out, err
	}
	if in.Group == "" {
		if len(out.Groups) > 8 {
			out.Groups = out.Groups[:8]
			out.Partial = true
		}
		for i := range out.Groups {
			if len(out.Groups[i].Members) > 6 {
				out.Groups[i].Members = out.Groups[i].Members[:6]
			}
		}
	}
	result, err := boundedStructured(&out, in.ResponseBytes, func() bool {
		if len(out.Groups) == 0 {
			return false
		}
		last := &out.Groups[len(out.Groups)-1]
		if len(last.Symbols) > 0 {
			last.Symbols = last.Symbols[:len(last.Symbols)-1]
		} else if len(last.Members) > 1 {
			last.Members = last.Members[:len(last.Members)-1]
		} else {
			out.Groups = out.Groups[:len(out.Groups)-1]
		}
		out.Partial = true
		return true
	})
	return result, out, err
}
