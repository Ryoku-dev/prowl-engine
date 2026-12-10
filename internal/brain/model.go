// Package brain manages private, globally qualified canonical notebook memories.
package brain

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/neur0map/prowl/internal/knowledge"
	"github.com/neur0map/prowl/internal/learning"
	"github.com/neur0map/prowl/internal/workspace"
)

type Owner struct {
	ProjectID  string `json:"project_id"`
	WorktreeID string `json:"worktree_id"`
}
type Ref struct {
	Owner Owner
	ID    string
}

func (r Ref) String() string {
	return "brain:v1/" + url.PathEscape(r.Owner.ProjectID) + "/" + url.PathEscape(r.Owner.WorktreeID) + "/" + url.PathEscape(r.ID)
}
func identifier(s string) bool {
	if s == "" || len(s) > 1024 || !utf8.ValidString(s) || s == "." || s == ".." {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) || r == '/' || r == '\\' {
			return false
		}
	}
	return true
}
func validOwner(o Owner) bool { return identifier(o.ProjectID) && identifier(o.WorktreeID) }
func ParseRef(s string) (Ref, error) {
	var r Ref
	if !strings.HasPrefix(s, "brain:v1/") {
		return r, ErrInvalid
	}
	p := strings.Split(strings.TrimPrefix(s, "brain:v1/"), "/")
	if len(p) != 3 {
		return r, ErrInvalid
	}
	for i := range p {
		v, e := url.PathUnescape(p[i])
		if e != nil || !identifier(v) {
			return r, ErrInvalid
		}
		p[i] = v
	}
	r = Ref{Owner{p[0], p[1]}, p[2]}
	if r.String() != s {
		return Ref{}, ErrInvalid
	}
	return r, nil
}

type Scope string

const (
	ScopeSession  Scope = "session"
	ScopeProject  Scope = "project"
	ScopeReusable Scope = "reusable"
)

type SelectionMode string

const (
	SelectCurrent  SelectionMode = "current"
	SelectProjects SelectionMode = "projects"
	SelectAll      SelectionMode = "all-projects"
)

type Selection struct {
	Mode        SelectionMode `json:"mode,omitempty"`
	ProjectIDs  []string      `json:"project_ids,omitempty"`
	WorktreeIDs []string      `json:"worktree_ids,omitempty"`
}
type Access struct {
	Current         Owner
	SessionID       string
	Selection       Selection
	IncludeReusable bool
}
type Origin struct {
	Owner    Owner  `json:"owner"`
	Root     string `json:"root,omitempty"`
	Revision string `json:"revision,omitempty"`
	Dirty    bool   `json:"dirty,omitempty"`
}
type Evidence struct {
	Origin Origin
	Anchor learning.Evidence
}
type NoteLocator struct {
	Owner      Owner
	Path       string
	Generation uint64
	Hash       string
}
type Memory struct {
	Ref       Ref
	Scope     Scope
	SessionID string
	Kind      knowledge.NotebookKind
	Origin    Origin
	Evidence  []Evidence
	Record    *learning.Record
	Document  *knowledge.Document
	Note      NoteLocator
	Parents   []Ref
	Version   uint64
}
type EventKey struct {
	Owner                 Owner
	ProducerID, Epoch, ID string
}
type Observation struct {
	Key                EventKey
	SessionID          string
	Origin             Origin
	Event              learning.Event
	Target, Supersedes *Ref
	Admission          string
}
type Receipt struct {
	Key    EventKey
	State  string
	Refs   []Ref
	More   bool
	Result *learning.Result
}
type Embedding struct {
	ModelID string
	Values  []float32
}
type Embedder interface {
	EmbedModelID() string
	Embed(context.Context, []string) ([][]float32, error)
}
type RecallRequest struct {
	Access               Access
	Query                string
	Embedding            *Embedding
	Limit, ResponseBytes int
	IncludeStale         bool
	ExcludeAutomatic     bool
}
type RecallResult struct {
	Memories []Memory
	More     bool
}
type GetRequest struct {
	Access           Access
	Ref              Ref
	ResponseBytes    int
	ExcludeAutomatic bool
}
type Budget struct {
	MaxEvents, MaxNotes, MaxBytes int
	MaxDuration                   time.Duration
}
type MaintenanceRequest struct {
	Selection Selection
	Current   Owner
	Budget    Budget
}
type MaintenanceResult struct {
	Events, Notes, PrunedEvents int
	More                        bool
	bytes                       int
}
type RefreshRequest struct {
	Access   Access
	Budget   Budget
	Embedder Embedder
}
type RefreshResult struct {
	Read, Changed, Missing, Conflicts, Embedded int
	More                                        bool
}
type PutNoteRequest struct {
	Owner Owner
	Note  knowledge.NotebookNote
}
type ForgetRequest struct {
	Access      Access
	Refs        []Ref
	All         bool
	Topic       string
	Secrets     bool
	AllSessions bool
}
type PurgeState string

const (
	PurgeComplete PurgeState = "complete"
	PurgePending  PurgeState = "pending"
)

type Barrier struct {
	Ref        Ref
	Generation uint64
}
type ForgetResult struct {
	Blocked            []Barrier
	Deleted, Preserved []Ref
	Purge              PurgeState
	OperationID        string
}
type ReenableRequest struct {
	Owner              Owner
	Ref                Ref
	ExpectedGeneration uint64
	Instruction        Observation
}
type ReenableResult struct {
	Ref       Ref
	Admission string
}
type ExportRequest struct {
	Access        Access
	Refs          []Ref
	Destination   string
	ResponseBytes int
	All           bool
}
type ExportResult struct{ Notes, Bytes int }
type Binding struct {
	Owner                  Owner
	SourceRoot, MemoryRoot string
	LegacyScopes           []string
	Policy                 workspace.Policy
	PolicyVersion          uint64
	Available              bool
}
type Registry interface {
	LookupTx(context.Context, *sql.Tx, Owner) (Binding, error)
	SelectTx(context.Context, *sql.Tx, Owner, Selection) ([]Binding, error)
}
type Retention struct {
	EventTTL      time.Duration
	MaxEventRows  int
	MaxEventBytes int64
}
type Options struct {
	Home       string
	Create     bool
	Registry   Registry
	Retention  Retention
	Foreground Budget
	Now        func() time.Time
}

var (
	ErrInvalid  = errors.New("invalid brain request")
	ErrPolicy   = errors.New("memory policy does not permit this operation")
	ErrNotFound = errors.New("memory not found or not accessible")
	ErrConflict = errors.New("memory generation or replay payload conflict")
	ErrCapacity = errors.New("memory journal capacity reached")
	ErrBlocked  = errors.New("memory admission is blocked")
	errSecret   = errors.New("secret-shaped memory content is not retained")
)

// Vault services operate on one dedicated notebook subtree, never on a vault tree.
type VaultRequest struct {
	Owner       Owner
	Destination string
}
type VaultPreview struct {
	Owner               Owner
	Source, Destination string
	Paths, Collisions   []string
	PolicyVersion       uint64
}
type VaultResult struct {
	Owner      Owner
	MemoryRoot string
	Notes      int
}

// LegacyImport explicitly identifies the old engine bundle and optional old index.
// Only validated learned/<auto_id>.md and the binding's known scopes are admitted.
type LegacyImportRequest struct {
	Owner                       Owner
	KnowledgeRoot, DatabasePath string
	Budget                      Budget
}
type LegacyImportResult struct {
	Imported, Skipped, Conflicts int
	More                         bool
	read, bytes                  int
}
