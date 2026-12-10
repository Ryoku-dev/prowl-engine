// Package learning retains scoped observations without silently turning an
// agent's suggestion into accepted project policy.
package learning

import (
	"time"

	"github.com/neur0map/prowl/internal/knowledge"
)

type Evidence struct {
	Path        string `json:"path"`
	LineStart   int    `json:"line_start,omitempty"`
	LineEnd     int    `json:"line_end,omitempty"`
	ContentHash string `json:"content_hash,omitempty"`
	Symbol      string `json:"symbol,omitempty"`
}
type Event struct {
	Version    int        `json:"v"`
	Kind       string     `json:"kind"`
	Session    string     `json:"session,omitempty"`
	Project    string     `json:"project,omitempty"`
	Agent      string     `json:"agent,omitempty"`
	Origin     string     `json:"origin,omitempty"`
	Topic      string     `json:"topic,omitempty"`
	Query      string     `json:"query,omitempty"`
	Command    string     `json:"command,omitempty"`
	Summary    string     `json:"summary,omitempty"`
	Outcome    string     `json:"outcome,omitempty"`
	ExitCode   int        `json:"exit_code,omitempty"`
	Cause      string     `json:"cause,omitempty"`
	Fix        string     `json:"fix,omitempty"`
	Target     string     `json:"target,omitempty"`
	Rating     string     `json:"rating,omitempty"`
	Supersedes string     `json:"supersedes,omitempty"`
	Evidence   []Evidence `json:"evidence,omitempty"`
	Timestamp  string     `json:"ts,omitempty"`
	ProducerID string     `json:"producer_id,omitempty"`
	Epoch      string     `json:"epoch,omitempty"`
	EventID    string     `json:"event_id,omitempty"`
}

type Result struct {
	Action string `json:"action"`
	ID     string `json:"id,omitempty"`
	Path   string `json:"path,omitempty"`
	Status string `json:"status,omitempty"`
	Trust  string `json:"trust,omitempty"`
	Reason string `json:"reason,omitempty"`
}

type Config struct {
	Enabled        bool `toml:"enabled"`
	MaxRecords     int  `toml:"max_records"`
	RetentionDays  int  `toml:"retention_days"`
	QueryThreshold int  `toml:"query_threshold"`
}

type Options struct {
	SourceRoot    string
	KnowledgeRoot string
	ConfigPath    string
	DatabasePath  string
	Resolve       knowledge.SymbolResolver
	Now           func() time.Time
	OnChange      func([]string)
	// Scope is stable owner identity; empty retains legacy source-path identity.
	Scope string
	// LegacyScopes are identity-bound aliases, never arbitrary cross-owner scopes.
	LegacyScopes []string
}

type Record struct {
	ID           string     `json:"id"`
	Topic        string     `json:"topic"`
	Kind         string     `json:"kind"`
	Status       string     `json:"status"`
	Trust        string     `json:"trust"`
	Scope        string     `json:"scope"`
	Session      string     `json:"session,omitempty"`
	Summary      string     `json:"summary"`
	Content      string     `json:"content"`
	Evidence     []Evidence `json:"evidence,omitempty"`
	Observations int        `json:"observations"`
	Helpful      int        `json:"helpful,omitempty"`
	CreatedAt    string     `json:"created_at"`
	UpdatedAt    string     `json:"updated_at"`
	ExpiresAt    string     `json:"expires_at"`
	Supersedes   string     `json:"supersedes,omitempty"`
	LastFailure  string     `json:"last_failure,omitempty"`
	LastEvent    string     `json:"last_event,omitempty"`
	Freshness    string     `json:"freshness"`
	Path         string     `json:"path"`
}

type RecallRequest struct {
	Query        string
	Limit        int
	IncludeStale bool
	Session      string
}

type HandoffRequest struct {
	Limit   int
	Session string
}

type ForgetRequest struct {
	IDs     []string
	Topic   string
	All     bool
	Purge   bool
	Secrets bool
}

type Status struct {
	Enabled     bool   `json:"enabled"`
	Scope       string `json:"scope"`
	Records     int    `json:"records"`
	Provisional int    `json:"provisional"`
	Verified    int    `json:"verified"`
	Expired     int    `json:"expired"`
	Stale       int    `json:"stale"`
}
