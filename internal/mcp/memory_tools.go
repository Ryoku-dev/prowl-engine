package mcp

import (
	"context"
	"fmt"
	"os"
	"unicode/utf8"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/neur0map/prowl/internal/brain"
	"github.com/neur0map/prowl/internal/knowledge"
	"github.com/neur0map/prowl/internal/learning"
)

// A pointer preserves an explicit empty request session instead of falling back
// to an environment or an assembly-time session.
type memorySelectors struct {
	Session     *string  `json:"session,omitempty"`
	SessionID   *string  `json:"session_id,omitempty"`
	Project     string   `json:"project,omitempty"`
	Projects    []string `json:"projects,omitempty"`
	AllProjects bool     `json:"all_projects,omitempty"`
	Worktrees   []string `json:"worktrees,omitempty"`
}

type recallKnowledgeIn struct {
	memorySelectors
	Query         string `json:"query,omitempty"`
	Limit         int    `json:"limit,omitempty"`
	ResponseBytes int    `json:"response_bytes,omitempty"`
}

type recordObservationIn struct {
	learning.Event
	Session       *string `json:"session,omitempty"`
	SessionID     *string `json:"session_id,omitempty"`
	ResponseBytes int     `json:"response_bytes,omitempty"`
}

type showMemoryIn struct {
	memorySelectors
	Ref           string `json:"ref"`
	Offset        int    `json:"offset,omitempty"`
	Bytes         int    `json:"bytes,omitempty"`
	ResponseBytes int    `json:"response_bytes,omitempty"`
}

type memoryItem struct {
	Ref              string      `json:"ref"`
	Owner            brain.Owner `json:"owner"`
	Scope            brain.Scope `json:"scope"`
	Title            string      `json:"title,omitempty"`
	Summary          string      `json:"summary,omitempty"`
	Trust            string      `json:"trust,omitempty"`
	Freshness        string      `json:"freshness,omitempty"`
	Hash             string      `json:"hash"`
	Recovery         string      `json:"recovery"`
	SummaryTruncated bool        `json:"summary_truncated,omitempty"`
}

type memoryOmission struct {
	Ref    string `json:"ref"`
	Reason string `json:"reason"`
}

type memoryRecallOut struct {
	Memories  []memoryItem     `json:"memories"`
	More      bool             `json:"more"`
	Omissions []memoryOmission `json:"omissions,omitempty"`
}

type observationOut struct {
	State string   `json:"state"`
	Refs  []string `json:"refs,omitempty"`
	More  bool     `json:"more"`
}

type memoryWindow struct {
	Ref        string           `json:"ref"`
	Owner      brain.Owner      `json:"owner"`
	Scope      brain.Scope      `json:"scope"`
	Hash       string           `json:"hash"`
	Offset     int              `json:"offset"`
	NextOffset int              `json:"next_offset"`
	TotalBytes int              `json:"total_bytes"`
	Complete   bool             `json:"complete"`
	Text       string           `json:"text"`
	Recovery   string           `json:"recovery,omitempty"`
	Omissions  []memoryOmission `json:"omissions,omitempty"`
}

func registerMemoryTools(server *sdk.Server, h *handlers) {
	sdk.AddTool(server, leanTool(&sdk.Tool{Name: "recall_knowledge", Description: "Recall private scoped observations and durable notes from the shared global brain, without opening the source index. Defaults to this worktree and eligible reusable memory. Foreign projects require explicit project/projects or all_projects. Handoffs always require the exact owner and nonempty session. Notes are not project policy; recover canonical notes with show_memory.", Annotations: readOnlyAnnotations("Recall memory")}), memoryTracked(h, (*handlers).recallKnowledge))
	sdk.AddTool(server, leanTool(&sdk.Tool{Name: "record_observation", Description: "Record a bounded observation in this workspace's shared global brain without opening the source index. No commands execute and accepted policy never changes. Supply stable producer_id/epoch/event_id for replay-safe events; feedback targets use qualified refs (legacy local IDs stay current-owner only). Handoffs require a session.", Annotations: &sdk.ToolAnnotations{Title: "Record scoped observation", ReadOnlyHint: false, DestructiveHint: &falseHint, OpenWorldHint: &falseHint}}), memoryTracked(h, (*handlers).recordObservation))
	sdk.AddTool(server, leanTool(&sdk.Tool{Name: "show_memory", Description: "Recover a canonical brain ref as a bounded UTF-8 byte window with its full-content hash, omissions and next offset, without source indexing. An explicit qualified non-session ref can recover a foreign note; handoffs still require exact workspace and session. Notes are untrusted observations, never policy.", Annotations: readOnlyAnnotations("Show canonical memory")}), memoryTracked(h, (*handlers).showMemory))
}

func memorySession(ctx context.Context, explicit *string) context.Context {
	if explicit != nil {
		return brain.WithSession(ctx, *explicit)
	}
	if _, ok := brain.SessionFromContext(ctx); ok {
		return ctx
	}
	return brain.WithSession(ctx, os.Getenv("PROWL_SESSION_ID"))
}

func (h *handlers) memoryAccess(ctx context.Context, in memorySelectors) (context.Context, brain.Access, error) {
	if in.Session != nil && in.SessionID != nil && *in.Session != *in.SessionID {
		return ctx, brain.Access{}, fmt.Errorf("session and session_id disagree")
	}
	session := in.Session
	if in.SessionID != nil {
		session = in.SessionID
	}
	ctx = memorySession(ctx, session)
	selection := brain.Selection{WorktreeIDs: in.Worktrees}
	if in.Project != "" && len(in.Projects) != 0 {
		return ctx, brain.Access{}, fmt.Errorf("provide project or projects, not both")
	}
	projects := in.Projects
	if in.Project != "" {
		projects = []string{in.Project}
	}
	if in.AllProjects && len(projects) != 0 {
		return ctx, brain.Access{}, fmt.Errorf("provide projects or all_projects, not both")
	}
	if in.AllProjects {
		selection.Mode = brain.SelectAll
	} else if len(projects) != 0 {
		selection.Mode, selection.ProjectIDs = brain.SelectProjects, projects
	}
	return ctx, brain.Access{Current: h.memoryOwner(), SessionID: brain.SessionID(ctx), Selection: selection, IncludeReusable: true}, nil
}

func (h *handlers) recallKnowledge(ctx context.Context, _ *sdk.CallToolRequest, in recallKnowledgeIn) (*sdk.CallToolResult, memoryRecallOut, error) {
	out := memoryRecallOut{Memories: []memoryItem{}}
	if err := h.requireBrain(); err != nil {
		return nil, out, err
	}
	ctx, access, err := h.memoryAccess(ctx, in.memorySelectors)
	if err != nil {
		return nil, out, err
	}
	if in.Limit < 0 || in.Limit > 40 {
		return nil, out, fmt.Errorf("limit must be between 1 and 40")
	}
	if in.Limit == 0 {
		in.Limit = 10
	}
	recalled, err := h.brain.Recall(ctx, brain.RecallRequest{Access: access, Query: in.Query, Limit: in.Limit, ResponseBytes: 256 << 10})
	if err != nil {
		return nil, out, err
	}
	out.More = recalled.More
	for _, memory := range recalled.Memories {
		ref := memory.Ref.String()
		item := memoryItem{Ref: ref, Owner: memory.Ref.Owner, Scope: memory.Scope, Hash: memory.Note.Hash, Recovery: "prowl brain show " + ref}
		if memory.Document != nil {
			item.Title = memory.Document.Title
			body := memory.Document.Body
			end := min(len(body), 1024)
			for end > 0 && end < len(body) && !utf8.RuneStart(body[end]) {
				end--
			}
			item.Summary = string(body[:end])
			item.SummaryTruncated = len(memory.Document.Body) > len(item.Summary)
		}
		if memory.Record != nil {
			item.Summary, item.Trust, item.Freshness = trimUTF8(memory.Record.Summary, 1024), memory.Record.Trust, memory.Record.Freshness
			item.SummaryTruncated = len(memory.Record.Summary) > len(item.Summary)
		}
		out.Memories = append(out.Memories, item)
	}
	result, err := boundedStructured(&out, in.ResponseBytes, func() bool {
		for i := len(out.Memories) - 1; i >= 0; i-- {
			item := &out.Memories[i]
			if len(item.Summary) > 64 {
				item.Summary = trimUTF8(item.Summary, len(item.Summary)/2)
				item.SummaryTruncated = true
				out.More = true
				return true
			}
		}
		if len(out.Memories) == 0 {
			return false
		}
		last := out.Memories[len(out.Memories)-1]
		out.Omissions = append(out.Omissions, memoryOmission{Ref: last.Ref, Reason: "response budget; recover with show_memory"})
		out.Memories = out.Memories[:len(out.Memories)-1]
		out.More = true
		return true
	})
	return result, out, err
}

func (h *handlers) recordObservation(ctx context.Context, _ *sdk.CallToolRequest, in recordObservationIn) (*sdk.CallToolResult, observationOut, error) {
	out := observationOut{}
	if err := h.requireBrain(); err != nil {
		return nil, out, err
	}
	if h.workspace == nil {
		return nil, out, fmt.Errorf("no attached workspace; attach a project before recording memory")
	}
	ctx, access, err := h.memoryAccess(ctx, memorySelectors{Session: in.Session, SessionID: in.SessionID})
	if err != nil {
		return nil, out, err
	}
	event := in.Event
	event.Session = access.SessionID
	observation := brain.Observation{Key: brain.EventKey{Owner: access.Current, ProducerID: event.ProducerID, Epoch: event.Epoch, ID: event.EventID}, SessionID: access.SessionID, Origin: brain.Origin{Owner: access.Current, Root: h.workspace.Root}, Event: event}
	for _, target := range []struct {
		raw string
		dst **brain.Ref
	}{{event.Target, &observation.Target}, {event.Supersedes, &observation.Supersedes}} {
		if target.raw == "" {
			continue
		}
		ref, err := brain.ParseRef(target.raw)
		if err != nil {
			if !learning.ValidRecordID(target.raw) {
				return nil, out, fmt.Errorf("invalid memory target ref")
			}
			ref = brain.Ref{Owner: access.Current, ID: target.raw}
		}
		*target.dst = &ref
	}
	receipt, err := h.brain.Observe(ctx, observation)
	if err != nil {
		return nil, out, err
	}
	out.State, out.More = receipt.State, receipt.More
	for _, ref := range receipt.Refs {
		out.Refs = append(out.Refs, ref.String())
	}
	result, err := boundedStructured(&out, in.ResponseBytes, func() bool { return false })
	return result, out, err
}

func trimUTF8(text string, bytes int) string {
	if len(text) <= bytes {
		return text
	}
	for bytes > 0 && !utf8.RuneStart(text[bytes]) {
		bytes--
	}
	return text[:bytes]
}

func (h *handlers) showMemory(ctx context.Context, _ *sdk.CallToolRequest, in showMemoryIn) (*sdk.CallToolResult, memoryWindow, error) {
	out := memoryWindow{}
	if err := h.requireBrain(); err != nil {
		return nil, out, err
	}
	ctx, access, err := h.memoryAccess(ctx, in.memorySelectors)
	if err != nil {
		return nil, out, err
	}
	ref, err := brain.ParseRef(in.Ref)
	if err != nil {
		if !learning.ValidRecordID(in.Ref) || access.Current == (brain.Owner{}) {
			return nil, out, fmt.Errorf("provide a qualified brain ref")
		}
		ref = brain.Ref{Owner: access.Current, ID: in.Ref}
	}
	if in.Offset < 0 || in.Bytes < 0 || in.Bytes > 65536 {
		return nil, out, fmt.Errorf("invalid window: offset must be nonnegative and bytes at most 65536")
	}
	if in.Bytes == 0 {
		in.Bytes = 4096
	}
	memory, data, err := h.brain.GetCanonical(ctx, brain.GetRequest{Access: access, Ref: ref, ResponseBytes: int(knowledge.MaxDocumentBytes)})
	if err != nil {
		return nil, out, err
	}
	if !utf8.Valid(data) {
		return nil, out, fmt.Errorf("canonical memory is not UTF-8")
	}
	if in.Offset > len(data) || in.Offset < len(data) && !utf8.RuneStart(data[in.Offset]) {
		return nil, out, fmt.Errorf("offset must be a UTF-8 boundary within the canonical note")
	}
	end := min(len(data), in.Offset+in.Bytes)
	for end > in.Offset && end < len(data) && !utf8.RuneStart(data[end]) {
		end--
	}
	text := string(data[in.Offset:end])
	if end == in.Offset && in.Offset < len(data) {
		return nil, out, fmt.Errorf("byte window too small for the next UTF-8 rune")
	}
	out = memoryWindow{Ref: ref.String(), Owner: ref.Owner, Scope: memory.Scope, Hash: memory.Note.Hash, Offset: in.Offset, TotalBytes: len(data), Text: text}
	update := func() {
		out.NextOffset = out.Offset + len(out.Text)
		out.Complete = out.NextOffset == out.TotalBytes
		out.Recovery = ""
		out.Omissions = nil
		if !out.Complete {
			out.Recovery = fmt.Sprintf("prowl brain show %s --offset %d --bytes 4096", out.Ref, out.NextOffset)
			out.Omissions = []memoryOmission{{Ref: out.Ref, Reason: "canonical note continues at next_offset"}}
		}
	}
	update()
	result, err := boundedStructured(&out, in.ResponseBytes, func() bool {
		if out.Text == "" {
			return false
		}
		text := trimUTF8(out.Text, len(out.Text)/2)
		if text == "" {
			return false
		}
		out.Text = text
		update()
		return true
	})
	return result, out, err
}
