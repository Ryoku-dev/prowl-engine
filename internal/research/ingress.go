package research

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/neur0map/prowl/internal/evidence"
	"github.com/neur0map/prowl/internal/netpolicy"
	"github.com/neur0map/prowl/internal/redact"
)

func sourceIdentity(src evidence.Source) (string, error) {
	// Location identity intentionally excludes content hashes and fetched times.
	// A forgotten location cannot evade a barrier by refreshing its contents.
	src.SHA256 = ""
	src.Trust = ""
	data, err := json.Marshal(src)
	if err != nil {
		return "", err
	}
	return digest(string(data)), nil
}

// Put is the common browser, HTTP, remote, and host ingress. Begin must precede
// the operation producing its bytes; persistence and search indexing are atomic.
func (s *Store) Put(ctx context.Context, req PutRequest) (Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var zero Record
	if req.Source.Kind == "" || req.Source.URI == "" || req.Provenance.Producer == "" || req.Provenance.Version == "" || len(req.Parents) > 32 || req.TTL < 0 || req.TTL > s.retention.TTL {
		return zero, ErrInvalid
	}
	if req.Source.StartLine < 0 || req.Source.EndLine < 0 || req.Source.EndLine < req.Source.StartLine {
		return zero, ErrInvalid
	}
	if len(req.Source.Kind) > 128 || len(req.Source.URI) > 16<<10 || len(req.Source.Path) > 16<<10 || len(req.Source.Revision) > 4096 || len(req.Title) > 4096 || len(req.ETag) > 4096 || len(req.LastModified) > 1024 || len(req.ContentType) > 256 {
		return zero, ErrCapacity
	}
	if len(req.Provenance.Producer)+len(req.Provenance.Version)+len(req.Provenance.Library)+len(req.Provenance.LibraryVersion)+len(req.Provenance.RequestedURL)+len(req.Provenance.FetchedURL) > 32<<10 {
		return zero, ErrCapacity
	}
	if len(req.Raw) == 0 && req.Text == "" {
		return zero, ErrInvalid
	}
	if int64(len(req.Raw)) > s.retention.MaxRecordBytes || int64(len(req.Text)) > s.retention.MaxRecordBytes {
		return zero, ErrCapacity
	}
	if !safeText(req.Text) || !safeText(req.Title) || !safeText(req.Source.URI) || !safeText(req.Source.Path) || !safeText(req.Source.Revision) || !safeText(req.Source.Kind) {
		return zero, ErrSecret
	}
	if !validHeader(req.ETag) || !validHeader(req.LastModified) || !validHeader(req.ContentType) {
		return zero, ErrInvalid
	}
	if _, n := redact.Text(string(req.Raw)); n != 0 || credentialPattern.Match(req.Raw) {
		return zero, ErrSecret
	}
	if strings.HasPrefix(req.Source.URI, "http://") || strings.HasPrefix(req.Source.URI, "https://") {
		u, err := parsePublicIdentity(req.Source.URI)
		if err != nil {
			return zero, err
		}
		req.Source.URI = u
	}
	req.Text = strings.ReplaceAll(req.Text, "\r\n", "\n")
	req.Source.Trust = ExternalTrust
	rawHash, textHash := hashBytes(req.Raw), hashBytes([]byte(req.Text))
	if req.Source.SHA256 != "" && req.Source.SHA256 != rawHash {
		return zero, ErrConflict
	}
	req.Source.SHA256 = rawHash
	sourceKey, err := sourceIdentity(req.Source)
	if err != nil {
		return zero, err
	}
	scope := scopeKey(req.Access)
	id := digest(Version, scope, sourceKey, rawHash, textHash)
	ttl := req.TTL
	if ttl == 0 {
		ttl = s.retention.TTL
	}
	fetched := s.now().UTC()
	r := Record{ID: id, Ref: reference(req.Access, id), Version: Version, Source: req.Source, Trust: ExternalTrust, Title: req.Title, RawHash: rawHash, TextHash: textHash, RawBytes: len(req.Raw), TextBytes: len(req.Text), Parents: append([]string(nil), req.Parents...), Provenance: req.Provenance, FetchedAt: fetched, CheckedAt: fetched, ExpiresAt: fetched.Add(ttl), ETag: req.ETag, LastModified: req.LastModified, ContentType: req.ContentType}
	data, err := json.Marshal(r)
	if err != nil {
		return zero, err
	}
	if len(data) > 64<<10 {
		return zero, ErrCapacity
	}
	if !safeText(string(data)) {
		return zero, ErrSecret
	}
	size := int64(len(data) + len(req.Raw) + len(req.Text))
	if size > s.retention.MaxRecordBytes || size > s.retention.MaxBytes {
		return zero, ErrCapacity
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return zero, err
	}
	defer tx.Rollback()
	b, err := s.ticket(ctx, tx, req.Access, req.Ticket)
	if err != nil {
		return zero, err
	}
	if !s.now().Before(r.ExpiresAt) {
		return zero, ErrConflict
	}
	keys := []string{"source:" + sourceKey, "id:" + id, "raw:" + rawHash, "text:" + textHash}
	if req.Provenance.RequestedURL != "" {
		keys = append(keys, "request:"+digest(req.Provenance.Producer, req.Provenance.RequestedURL))
	}
	for _, key := range keys {
		// Empty representations must not block every unrelated text-only/raw-only item.
		if key == "raw:"+hashBytes(nil) || key == "text:"+hashBytes(nil) {
			continue
		}
		var n int
		err = tx.QueryRowContext(ctx, `SELECT count(*) FROM research_barriers WHERE scope=? AND key=?`, scope, key).Scan(&n)
		if err != nil {
			return zero, err
		}
		if n != 0 {
			return zero, ErrBlocked
		}
	}
	seen := map[string]bool{}
	for _, parent := range req.Parents {
		if seen[parent] || parent == id {
			return zero, ErrInvalid
		}
		seen[parent] = true
		if _, err = s.load(ctx, tx, req.Access, parent, b.PolicyVersion); err != nil {
			return zero, err
		}
	}
	// Repeated ingress preserves original fetch time, expiry, content, and lineage.
	// Only the actual latest check time and HTTP validators are mutable.
	existing, err := s.load(ctx, tx, req.Access, id, b.PolicyVersion)
	if err == nil {
		if !equalParents(existing.Parents, req.Parents) {
			return zero, ErrConflict
		}
		existing.CheckedAt = s.now().UTC()
		existing.ETag = req.ETag
		existing.LastModified = req.LastModified
		existing.ContentType = req.ContentType
		if e := s.updateMetadata(ctx, tx, existing); e != nil {
			return zero, e
		}
		if e := tx.Commit(); e != nil {
			return zero, e
		}
		return existing, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return zero, err
	}
	if _, err = s.pruneScope(ctx, tx, req.Access, b.PolicyVersion); err != nil {
		return zero, err
	}
	for {
		var count int
		var used int64
		if err = tx.QueryRowContext(ctx, `SELECT count(*),coalesce(sum(bytes),0) FROM research_records`).Scan(&count, &used); err != nil {
			return zero, err
		}
		if count < s.retention.MaxRecords && used+size <= s.retention.MaxBytes {
			break
		}
		// Never evict a different session's data as a side effect of this ingress.
		var victim string
		err = tx.QueryRowContext(ctx, `SELECT id FROM research_records WHERE scope=? ORDER BY fetched,id LIMIT 1`, scope).Scan(&victim)
		if errors.Is(err, sql.ErrNoRows) {
			return zero, ErrCapacity
		}
		if err != nil {
			return zero, err
		}
		victims, e := descendantIDs(ctx, tx, scope, victim)
		if e != nil {
			return zero, e
		}
		for _, v := range victims {
			if seen[v] {
				return zero, ErrCapacity
			}
		}
		for _, v := range victims {
			if err = deleteRecord(ctx, tx, v); err != nil {
				return zero, err
			}
		}
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO research_records(id,scope,policy,source_key,raw,text,metadata,expires,fetched,checked,bytes) VALUES(?,?,?,?,?,?,?,?,?,?,?)`, id, scope, b.PolicyVersion, sourceKey, nonNil(req.Raw), req.Text, data, r.ExpiresAt.UnixNano(), fetched.UnixNano(), r.CheckedAt.UnixNano(), size); err != nil {
		return zero, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO research_fts(id,text) VALUES(?,?)`, id, req.Text); err != nil {
		return zero, err
	}
	for _, parent := range req.Parents {
		if _, err = tx.ExecContext(ctx, `INSERT INTO research_edges(scope,parent,child) VALUES(?,?,?)`, scope, parent, id); err != nil {
			return zero, err
		}
	}
	if err = tx.Commit(); err != nil {
		return zero, err
	}
	return r, nil
}

func equalParents(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
func nonNil(v []byte) []byte {
	if v == nil {
		return []byte{}
	}
	return v
}
func deleteRecord(ctx context.Context, tx *sql.Tx, id string) error {
	for _, q := range []string{`DELETE FROM research_fts WHERE id=?`, `DELETE FROM research_records WHERE id=?`, `DELETE FROM research_edges WHERE child=?`} {
		if _, err := tx.ExecContext(ctx, q, id); err != nil {
			return err
		}
	}
	return nil
}

func parsePublicIdentity(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || !safeText(raw) {
		return "", ErrInvalid
	}
	for key, values := range u.Query() {
		for _, value := range values {
			if !safeText(key + "=" + value) {
				return "", ErrSecret
			}
		}
	}
	// CanonicalURL is an identity operation, not authorization. Actual requests
	// still use the shared dial/redirect policy; Put itself does no network I/O.
	canonical, err := netpolicy.CanonicalURL(u)
	if err != nil {
		return "", ErrInvalid
	}
	return canonical, nil
}

// IngestResults retains explicitly host-supplied snippets, never verified facts.
// It performs no network calls. One bounded page is atomic at each Put boundary;
// partial ingestion is returned alongside any later error.
func (s *Store) IngestResults(ctx context.Context, req IngestResultsRequest) ([]Record, error) {
	if req.Provider == "" || len(req.Provider) > 256 || !safeText(req.Provider) || len(req.Results) > 50 {
		return nil, ErrInvalid
	}
	if len(req.Results) == 0 {
		s.mu.Lock()
		defer s.mu.Unlock()
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return nil, err
		}
		defer tx.Rollback()
		_, err = s.ticket(ctx, tx, req.Access, req.Ticket)
		return []Record{}, err
	}
	records := make([]Record, 0, len(req.Results))
	for _, item := range req.Results {
		if !safeText(item.Title) || !safeText(item.Snippet) || len(item.Title) > 4096 || len(item.Snippet) > 64<<10 || !utf8.ValidString(item.URL) {
			return records, ErrSecret
		}
		canonical, err := parsePublicIdentity(item.URL)
		if err != nil {
			return records, err
		}
		raw, err := json.Marshal(item)
		if err != nil {
			return records, err
		}
		r, err := s.Put(ctx, PutRequest{
			Access: req.Access, Ticket: req.Ticket,
			Source: evidence.Source{Kind: "search-snippet", URI: canonical},
			Raw:    raw, Text: item.Title + "\n" + item.Snippet, Title: item.Title,
			Provenance: Provenance{Producer: req.Provider, Version: "search-result.v1", Library: req.Library},
		})
		if err != nil {
			return records, err
		}
		records = append(records, r)
	}
	return records, nil
}

func (s *Store) ProviderSearch(ctx context.Context, req ProviderSearchRequest) ([]Record, error) {
	if req.Provider == nil {
		return nil, ErrInvalid
	}
	if err := ValidateProviderQuery(req.Query); err != nil {
		return nil, err
	}
	ticket, err := s.Begin(ctx, req.Access)
	if err != nil {
		return nil, err
	}
	results, err := req.Provider.Search(ctx, req.Query)
	if err != nil {
		return nil, err
	}
	limit := req.Query.Limit
	if limit == 0 {
		limit = 10
	}
	if len(results) > limit {
		return nil, ErrBudget
	}
	return s.IngestResults(ctx, IngestResultsRequest{Access: req.Access, Ticket: ticket, Provider: req.Provider.Name(), Results: results})
}
