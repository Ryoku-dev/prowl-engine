// Package research retains bounded, temporary, untrusted evidence without loading
// a source index or a model. References identify evidence; they grant no access.
package research

import (
	"context"
	"errors"
	"time"

	"github.com/neur0map/prowl/internal/brain"
	"github.com/neur0map/prowl/internal/evidence"
	"github.com/neur0map/prowl/internal/learning"
	"github.com/neur0map/prowl/internal/netpolicy"
)

const Version = "research.v1"
const ExternalTrust = "external-untrusted"

var (
	ErrInvalid  = errors.New("invalid research request")
	ErrPolicy   = errors.New("research privacy policy denies access")
	ErrNotFound = errors.New("research evidence not found or not accessible")
	ErrBlocked  = errors.New("research evidence replay blocked")
	ErrConflict = errors.New("research hash, scope, or generation conflict")
	ErrCapacity = errors.New("research retention capacity reached")
	ErrBudget   = errors.New("research response exceeds budget")
	ErrSecret   = errors.New("research input contains credential-like or private query data")
	ErrProvider = errors.New("research provider request failed")
)

type Access struct {
	Owner     brain.Owner `json:"owner"`
	SessionID string      `json:"session_id,omitempty"`
}

// Ticket must be captured before starting asynchronous ingress. Its fields are
// opaque and scope-bound; Begin is cheap and does not retain source content.
type Ticket struct {
	scope      string
	policy     uint64
	generation int64
	started    time.Time
}

type Retention struct {
	TTL            time.Duration
	MaxBytes       int64
	MaxRecords     int
	MaxRecordBytes int64
	MaxBarriers    int
}

type Options struct {
	Start     string
	Home      string
	Owner     brain.Owner
	Retention Retention
	Network   netpolicy.Policy
	Now       func() time.Time
	// Registry is for an embedding host with its own identity registry or isolated
	// fixtures. It must implement the same live policy predicates as workspace.
	Registry brain.Registry
}

type Provenance struct {
	Producer       string `json:"producer"`
	Version        string `json:"version"`
	Library        string `json:"library,omitempty"`
	LibraryVersion string `json:"library_version,omitempty"`
	RequestedURL   string `json:"requested_url,omitempty"`
	FetchedURL     string `json:"fetched_url,omitempty"`
}

type PutRequest struct {
	Access       Access
	Ticket       Ticket
	Source       evidence.Source
	Raw          []byte
	Text         string
	Title        string
	Parents      []string
	Provenance   Provenance
	TTL          time.Duration
	ETag         string
	LastModified string
	ContentType  string
}

type Record struct {
	ID           string          `json:"id"`
	Ref          string          `json:"ref"`
	Version      string          `json:"version"`
	Source       evidence.Source `json:"source"`
	Trust        string          `json:"trust"`
	Title        string          `json:"title,omitempty"`
	RawHash      string          `json:"raw_hash"`
	TextHash     string          `json:"text_hash"`
	RawBytes     int             `json:"raw_bytes"`
	TextBytes    int             `json:"text_bytes"`
	Parents      []string        `json:"parents,omitempty"`
	Provenance   Provenance      `json:"provenance"`
	FetchedAt    time.Time       `json:"fetched_at"`
	CheckedAt    time.Time       `json:"checked_at"`
	ExpiresAt    time.Time       `json:"expires_at"`
	ETag         string          `json:"etag,omitempty"`
	LastModified string          `json:"last_modified,omitempty"`
	ContentType  string          `json:"content_type,omitempty"`
}

type GetRequest struct {
	Access Access
	ID     string
}

type WindowRequest struct {
	Access         Access
	ID             string
	Representation string // "raw" or "text"
	Hash           string // mandatory full representation SHA-256
	Offset         int    // zero-based byte offset; raw bytes are never normalized
	Limit          int
}

type Window struct {
	Record         Record `json:"record"`
	Representation string `json:"representation"`
	Hash           string `json:"hash"`
	Offset         int    `json:"offset"`
	NextOffset     int    `json:"next_offset"`
	Data           []byte `json:"data"`
	Complete       bool   `json:"complete"`
}

type SearchRequest struct {
	Access        Access
	Query         string
	Limit         int
	ResponseBytes int
	SnippetBytes  int
}

type Hit struct {
	Record  Record `json:"record"`
	Snippet string `json:"snippet"`
	Offset  int    `json:"offset"`
	End     int    `json:"end"`
	Hash    string `json:"hash"`
}

type SearchResult struct {
	Hits     []Hit             `json:"hits"`
	Coverage evidence.Coverage `json:"coverage"`
}

type FetchRequest struct {
	Access   Access
	URL      string
	TTL      time.Duration
	MaxBytes int64
}

type FetchResult struct {
	Record      Record `json:"record"`
	NotModified bool   `json:"not_modified"`
}

type ForgetRequest struct {
	Access Access
	IDs    []string
}

type ForgetResult struct {
	Deleted    int         `json:"deleted"`
	Lessons    []brain.Ref `json:"lessons,omitempty"`
	Preserved  []brain.Ref `json:"preserved,omitempty"`
	Operations []string    `json:"operations,omitempty"`
	Pending    bool        `json:"pending"`
}

// Provider is selected explicitly by the caller. Search never calls a provider
// unless ProviderSearch is requested with an Explicit query.
type Provider interface {
	Name() string
	Search(context.Context, ProviderQuery) ([]ProviderResult, error)
}

type ProviderQuery struct {
	Query    string
	Explicit bool
	Limit    int
}

type ProviderResult struct {
	URL     string `json:"url"`
	Title   string `json:"title"`
	Snippet string `json:"snippet"`
}

type ProviderSearchRequest struct {
	Access   Access
	Provider Provider
	Query    ProviderQuery
}

type IngestResultsRequest struct {
	Access   Access
	Ticket   Ticket
	Provider string
	Library  string
	Results  []ProviderResult
}

// PositiveEvidence describes an actual host-observed success, not an inference
// from a search snippet. Both a positive observation and current local anchors
// are required for a canonical, provisional brain lesson.
type PositiveEvidence struct {
	Kind        string              `json:"kind"` // "test-passed" or "user-confirmed"
	Observation string              `json:"observation"`
	Anchors     []learning.Evidence `json:"anchors"`
}

type PromoteRequest struct {
	Access   Access
	ID       string
	Summary  string
	Evidence PositiveEvidence
}

type LessonResult struct {
	Receipt brain.Receipt `json:"receipt"`
	Refs    []brain.Ref   `json:"refs"`
}
