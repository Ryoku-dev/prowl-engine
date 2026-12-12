// Package context compiles bounded, cited context packets shared by CLI, MCP,
// the web workbench, and editor integrations.
package context

import (
	"context"
	"fmt"

	"github.com/neur0map/prowl/internal/brain"
)

// Mode controls progressive disclosure.
type Mode string

const (
	ModeCompact         Mode = "compact"
	ModeStandard        Mode = "standard"
	ModeFull            Mode = "full"
	PacketSchemaVersion      = "prowl.context/v1"
)

// Request asks the compiler for bounded project context.
type Request struct {
	Question        string            `json:"question,omitempty"`
	IDs             []string          `json:"ids,omitempty"`
	Mode            Mode              `json:"mode,omitempty"`
	BudgetTokens    int               `json:"budget_tokens,omitempty"`
	BudgetBytes     int               `json:"budget_bytes,omitempty"`
	ResponseBytes   int               `json:"response_bytes,omitempty"`
	ResponseTokens  int               `json:"response_tokens,omitempty"`
	Filters         map[string]string `json:"filters,omitempty"`
	MemorySelection brain.Selection   `json:"memory_selection,omitzero"`
	SessionID       string            `json:"session_id,omitempty"`
	// Context is the execution context for the backwards-compatible Search/Get
	// entry points. Transports should prefer Execute or SearchContext/GetContext.
	Context context.Context `json:"-"`
	// Reranker overrides the service-level semantic reranker for a single
	// request. It is runtime-only and never serialized.
	Reranker SemanticReranker `json:"-"`
}

// Citation points to deterministic evidence.
type Citation struct {
	URI         string `json:"uri"`
	Path        string `json:"path,omitempty"`
	LineStart   int    `json:"line_start,omitempty"`
	LineEnd     int    `json:"line_end,omitempty"`
	ContentHash string `json:"content_hash,omitempty"`
	ByteOffset  int    `json:"byte_offset,omitempty"`
	ByteEnd     int    `json:"byte_end,omitempty"`
	// HashLineEnd narrows ContentHash to an upstream excerpt starting at
	// LineStart. Zero means the hash covers the complete cited range.
	HashLineEnd int           `json:"hash_line_end,omitempty"`
	Origin      *brain.Origin `json:"origin,omitempty"`
}

// Item is one selected context unit.
type Item struct {
	ID              string     `json:"id"`
	Kind            string     `json:"kind"`
	Title           string     `json:"title"`
	Summary         string     `json:"summary,omitempty"`
	Content         string     `json:"content,omitempty"`
	WhySelected     []string   `json:"why_selected"`
	Freshness       string     `json:"freshness"`
	Confidence      float64    `json:"confidence"`
	Audience        []string   `json:"audience"`
	Citations       []Citation `json:"citations"`
	DetailResource  string     `json:"detail_resource"`
	EstimatedTokens int        `json:"estimated_tokens"`
}

// Budget reports requested and consumed estimated context cost.
type Budget struct {
	RequestedTokens         int `json:"requested_tokens,omitempty"`
	RequestedBytes          int `json:"requested_bytes,omitempty"`
	EstimatedTokens         int `json:"estimated_tokens"`
	EstimatedBytes          int `json:"estimated_bytes"`
	ExactBytes              int `json:"exact_bytes"`
	ResponseRequestedBytes  int `json:"response_requested_bytes,omitempty"`
	ResponseRequestedTokens int `json:"response_requested_tokens,omitempty"`
	ResponseBytes           int `json:"response_bytes,omitempty"`
	ResponseEstimatedTokens int `json:"response_estimated_tokens,omitempty"`
}

// Packet is the stable context result shared by every transport.
type Packet struct {
	SchemaVersion string         `json:"schema_version"`
	Question      string         `json:"question,omitempty"`
	Summary       string         `json:"summary"`
	Items         []Item         `json:"items"`
	Budget        Budget         `json:"budget"`
	Omitted       map[string]int `json:"omitted"`
	Next          []string       `json:"next"`
	PacketID      string         `json:"packet_id,omitempty"`
	Generation    string         `json:"generation,omitempty"`
	OmittedIDs    []string       `json:"omitted_ids,omitempty"`
	TraceID       string         `json:"-"`
}

// Validate rejects ambiguous or unbounded requests.
func (request *Request) Validate() error {
	if request.Mode == "" {
		request.Mode = ModeCompact
	}
	switch request.Mode {
	case ModeCompact, ModeStandard, ModeFull:
	default:
		return fmt.Errorf("unknown context mode %q", request.Mode)
	}
	if request.BudgetTokens < 0 || request.BudgetBytes < 0 || request.ResponseBytes < 0 || request.ResponseTokens < 0 {
		return fmt.Errorf("context budgets cannot be negative")
	}
	if request.Mode == ModeFull && request.BudgetTokens == 0 && request.BudgetBytes == 0 {
		return fmt.Errorf("full context requires --budget-tokens or --budget-bytes")
	}
	if len(request.Question) > 8192 || len(request.IDs) > 128 || len(request.SessionID) > 1024 {
		return fmt.Errorf("context request exceeds its question, ID, or session limit")
	}
	if request.IDs == nil {
		request.IDs = []string{}
	}
	if request.Filters == nil {
		request.Filters = map[string]string{}
	}
	return nil
}

func emptyPacket(request Request) Packet {
	return Packet{
		SchemaVersion: PacketSchemaVersion, Question: request.Question, Items: []Item{}, Omitted: map[string]int{}, Next: []string{},
		Budget: Budget{RequestedTokens: request.BudgetTokens, RequestedBytes: request.BudgetBytes, ResponseRequestedBytes: request.ResponseBytes, ResponseRequestedTokens: request.ResponseTokens},
	}
}
