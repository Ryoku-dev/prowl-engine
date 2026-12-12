package research

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/neur0map/prowl/internal/evidence"
	"strings"
)

// Fetch uses only netpolicy and the source/model-free docs extractor. It never
// calls a search provider and never treats cached validators as authorization.
func (s *Store) Fetch(ctx context.Context, req FetchRequest) (FetchResult, error) {
	var out FetchResult
	if !safeText(req.URL) || len(req.URL) > 16<<10 || req.TTL < 0 || req.TTL > s.retention.TTL {
		return out, ErrInvalid
	}
	canonical, err := parsePublicIdentity(req.URL)
	if err != nil {
		return out, err
	}
	ticket, err := s.Begin(ctx, req.Access)
	if err != nil {
		return out, err
	}
	maxBytes := req.MaxBytes
	if maxBytes == 0 {
		maxBytes = max(1, s.retention.MaxRecordBytes/2)
	}
	if maxBytes < 1 || maxBytes > s.retention.MaxRecordBytes {
		return out, ErrInvalid
	}
	cached, err := s.fetchCached(ctx, req.Access, canonical)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return out, err
	}
	document, err := fetchDocument(ctx, canonical, s.network, maxBytes, s.retention.MaxRecordBytes, cached)
	if err != nil {
		return out, err
	}
	if document.notModified {
		r, e := s.revalidated(ctx, req.Access, ticket, cached.ID)
		return FetchResult{Record: r, NotModified: true}, e
	}
	r, err := s.Put(ctx, PutRequest{Access: req.Access, Ticket: ticket, Source: evidence.Source{Kind: "http-fetch", URI: document.finalURL}, Raw: document.raw, Text: document.text, Title: document.title, TTL: req.TTL, ETag: document.etag, LastModified: document.lastModified, ContentType: document.contentType, Provenance: httpProvenance(canonical, document.finalURL)})
	return FetchResult{Record: r}, err
}

func (s *Store) fetchCached(ctx context.Context, a Access, requested string) (Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Record{}, err
	}
	defer tx.Rollback()
	b, err := s.gate(ctx, tx, a, false)
	if err != nil {
		return Record{}, err
	}
	var data []byte
	err = tx.QueryRowContext(ctx, `SELECT metadata FROM research_records WHERE scope=? AND policy=? AND expires>? AND json_extract(metadata,'$.provenance.requested_url')=? AND json_extract(metadata,'$.source.kind')='http-fetch' ORDER BY checked DESC,fetched DESC,id LIMIT 1`, scopeKey(a), b.PolicyVersion, s.now().UnixNano(), requested).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return Record{}, ErrNotFound
	}
	if err != nil {
		return Record{}, err
	}
	var r Record
	err = json.Unmarshal(data, &r)
	return r, err
}

func (s *Store) revalidated(ctx context.Context, a Access, t Ticket, id string) (Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Record{}, err
	}
	defer tx.Rollback()
	b, err := s.ticket(ctx, tx, a, t)
	if err != nil {
		return Record{}, err
	}
	r, err := s.load(ctx, tx, a, id, b.PolicyVersion)
	if err != nil {
		return Record{}, err
	}
	var raw, text []byte
	if err = tx.QueryRowContext(ctx, `SELECT raw,text FROM research_records WHERE id=?`, id).Scan(&raw, &text); err != nil {
		return Record{}, err
	}
	if hashBytes(raw) != r.RawHash || hashBytes(text) != r.TextHash {
		return Record{}, ErrConflict
	}
	r.CheckedAt = s.now().UTC()
	if err = s.updateMetadata(ctx, tx, r); err != nil {
		return Record{}, err
	}
	if err = tx.Commit(); err != nil {
		return Record{}, err
	}
	return r, nil
}

func validHeader(v string) bool { return !strings.ContainsAny(v, "\r\n\x00") }
