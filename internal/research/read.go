package research

import (
	"context"
	"net/url"
	"time"

	"github.com/neur0map/prowl/internal/evidence"
	"github.com/neur0map/prowl/internal/netpolicy"
)

// ReadOptions contains only network and bounded extraction settings. A stateless
// read has no project, owner, session, brain home, source index, or cache identity.
type ReadOptions struct {
	Network      netpolicy.Policy
	MaxBytes     int64
	MaxTextBytes int64
	Now          func() time.Time
}

type ReadRequest struct {
	URL      string
	Explicit bool
	MaxBytes int64
}

type ReadResult struct {
	Source      evidence.Source `json:"source"`
	Title       string          `json:"title,omitempty"`
	Raw         []byte          `json:"raw"`
	Text        string          `json:"text"`
	RawHash     string          `json:"raw_hash"`
	TextHash    string          `json:"text_hash"`
	ContentType string          `json:"content_type"`
	Provenance  Provenance      `json:"provenance"`
	FetchedAt   time.Time       `json:"fetched_at"`
}

// Read performs an explicitly requested fresh external read, never persistence
// or cached-content access. Retention settings, missing projects, memory-off,
// sensitive and excluded workspace state do not convert it into a cache lookup.
// No workspace/brain is located or created, and no owner/source data is uploaded.
func Read(ctx context.Context, opts ReadOptions, req ReadRequest) (ReadResult, error) {
	var out ReadResult
	if !req.Explicit || req.URL == "" || len(req.URL) > 16<<10 {
		return out, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return out, err
	}
	maxBytes := opts.MaxBytes
	if maxBytes == 0 {
		maxBytes = 1 << 20
	}
	maxText := opts.MaxTextBytes
	if maxText == 0 {
		maxText = 2 << 20
	}
	if maxBytes < 1 || maxBytes > 64<<20 || maxText < 1 || maxText > 64<<20 || req.MaxBytes < 0 {
		return out, ErrInvalid
	}
	if req.MaxBytes > 0 {
		if req.MaxBytes > maxBytes {
			return out, ErrBudget
		}
		maxBytes = req.MaxBytes
	}
	u, err := url.Parse(req.URL)
	if err != nil {
		return out, ErrInvalid
	}
	canonical, err := netpolicy.CanonicalURL(u)
	if err != nil {
		return out, ErrInvalid
	}
	document, err := fetchDocument(ctx, canonical, opts.Network, maxBytes, maxText, Record{})
	if err != nil {
		return out, err
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	rawHash := hashBytes(document.raw)
	return ReadResult{Source: evidence.Source{Kind: "http-read", URI: document.finalURL, SHA256: rawHash, Trust: ExternalTrust}, Title: document.title, Raw: document.raw, Text: document.text, RawHash: rawHash, TextHash: hashBytes([]byte(document.text)), ContentType: document.contentType, Provenance: httpProvenance(canonical, document.finalURL), FetchedAt: now().UTC()}, nil
}

// Read delegates only immutable network/budget settings. It does not consult the
// store, even when closed or blocked, and cannot retrieve any cached material.
func (s *Store) Read(ctx context.Context, req ReadRequest) (ReadResult, error) {
	return Read(ctx, ReadOptions{Network: s.network, MaxBytes: min(64<<20, max(1, s.retention.MaxRecordBytes/2)), MaxTextBytes: min(64<<20, s.retention.MaxRecordBytes), Now: s.now}, req)
}
