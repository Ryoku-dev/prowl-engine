package research

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/neur0map/prowl/internal/evidence"
)

// Recover returns an exact byte window only after validating the full retained
// representation against the caller's expected hash and the stored hash.
func (s *Store) Recover(ctx context.Context, req WindowRequest) (Window, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out Window
	if req.Offset < 0 || req.Limit < 1 || req.Limit > 1<<20 || !idValid(req.Hash) || (req.Representation != "raw" && req.Representation != "text") {
		return out, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	b, err := s.gate(ctx, tx, req.Access, false)
	if err != nil {
		return out, err
	}
	if _, err = s.pruneScope(ctx, tx, req.Access, b.PolicyVersion); err != nil {
		return out, err
	}
	r, err := s.load(ctx, tx, req.Access, req.ID, b.PolicyVersion)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			if e := tx.Commit(); e != nil {
				return out, e
			}
		}
		return out, err
	}
	expected := r.RawHash
	column := "raw"
	if req.Representation == "text" {
		expected = r.TextHash
		column = "text"
	}
	if req.Hash != expected {
		return out, ErrConflict
	}
	var all []byte
	if err = tx.QueryRowContext(ctx, `SELECT `+column+` FROM research_records WHERE id=?`, req.ID).Scan(&all); err != nil {
		return out, err
	}
	if hashBytes(all) != expected {
		return out, ErrConflict
	}
	if req.Offset > len(all) {
		return out, ErrInvalid
	}
	end := min(len(all), req.Offset+req.Limit)
	// Byte addressing also works for non-UTF8 raw data; no Unicode repair or
	// newline normalization is allowed in an exact recovery operation.
	if err = tx.Commit(); err != nil {
		return out, err
	}
	return Window{Record: r, Representation: req.Representation, Hash: expected, Offset: req.Offset, NextOffset: end, Data: all[req.Offset:end], Complete: end == len(all)}, nil
}

func searchTerms(query string) []string {
	seen := map[string]bool{}
	var out []string
	for _, term := range strings.FieldsFunc(strings.ToLower(query), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' }) {
		if !seen[term] {
			seen[term] = true
			out = append(out, term)
		}
	}
	return out
}

// Search is local FTS5 only. Filtering by exact owner/session, live policy
// revision, and expiry occurs before ranking and limits.
func (s *Store) Search(ctx context.Context, req SearchRequest) (SearchResult, error) {
	return s.retrieve(ctx, req, false)
}

// List returns recent metadata without loading retained page bodies.
func (s *Store) List(ctx context.Context, access Access, limit, responseBytes int) (SearchResult, error) {
	return s.retrieve(ctx, SearchRequest{Access: access, Limit: limit, ResponseBytes: responseBytes}, true)
}

func (s *Store) retrieve(ctx context.Context, req SearchRequest, list bool) (SearchResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := SearchResult{Coverage: evidence.Coverage{Complete: true}}
	if req.Limit == 0 {
		req.Limit = 10
	}
	if req.ResponseBytes == 0 {
		req.ResponseBytes = 64 << 10
	}
	if req.SnippetBytes == 0 {
		req.SnippetBytes = 320
	}
	if req.Limit < 1 || req.Limit > 100 || req.ResponseBytes < 2 || req.ResponseBytes > 1<<20 || req.SnippetBytes < 1 || req.SnippetBytes > 4096 || len(req.Query) > 4096 || !safeText(req.Query) {
		return out, ErrInvalid
	}
	terms := searchTerms(req.Query)
	if !list && (len(terms) == 0 || len(terms) > 32) {
		return out, ErrInvalid
	}
	quoted := make([]string, len(terms))
	for i, t := range terms {
		quoted[i] = "\"" + strings.ReplaceAll(t, "\"", "\"\"") + "\""
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	b, err := s.gate(ctx, tx, req.Access, false)
	if err != nil {
		return out, err
	}
	if _, err = s.pruneScope(ctx, tx, req.Access, b.PolicyVersion); err != nil {
		return out, err
	}
	query := `SELECT r.metadata,'' FROM research_records r WHERE `
	args := make([]any, 0, 5)
	if !list {
		query = `SELECT r.metadata,r.text FROM research_fts JOIN research_records r ON r.id=research_fts.id WHERE research_fts MATCH ? AND `
		args = append(args, strings.Join(quoted, " AND "))
	}
	args = append(args, scopeKey(req.Access), b.PolicyVersion, s.now().UnixNano(), req.Limit+1)
	rows, err := tx.QueryContext(ctx, query+`r.scope=? AND r.policy=? AND r.expires>? ORDER BY r.fetched DESC,r.id LIMIT ?`, args...)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	used := 0
	for rows.Next() {
		if len(out.Hits) == req.Limit {
			out.Coverage.Complete = false
			out.Coverage.Reason = "result limit"
			break
		}
		var metadata []byte
		var text string
		if err = rows.Scan(&metadata, &text); err != nil {
			return out, err
		}
		var r Record
		if err = json.Unmarshal(metadata, &r); err != nil {
			return out, err
		}
		if !list && hashBytes([]byte(text)) != r.TextHash {
			return out, ErrConflict
		}
		start, end := snippetRange(text, terms, req.SnippetBytes)
		hit := Hit{Record: r, Snippet: text[start:end], Offset: start, End: end, Hash: r.TextHash}
		encoded, err := json.Marshal(hit)
		if err != nil {
			return out, err
		}
		// Keep JSON array punctuation and enclosing coverage metadata in budget.
		if used+len(encoded)+1+256 > req.ResponseBytes {
			if len(out.Hits) == 0 {
				return SearchResult{}, ErrBudget
			}
			out.Coverage.Complete = false
			out.Coverage.Reason = "response byte limit"
			break
		}
		used += len(encoded) + 1
		out.Hits = append(out.Hits, hit)
	}
	if err = rows.Err(); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return out, err
	}
	out.Coverage.Matched = len(out.Hits)
	if err = rows.Close(); err != nil {
		return out, err
	}
	if err = tx.Commit(); err != nil {
		return out, err
	}
	return out, nil
}

func snippetRange(text string, terms []string, budget int) (int, int) {
	// FTS rank selects the record; this is only a recoverable excerpt, not a
	// semantic summary. Search the original bytes to preserve exact offsets even
	// where Unicode case folding changes the encoded string length.
	at := -1
	for offset, r := range text {
		if at >= 0 {
			break
		}
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' {
			continue
		}
		for _, term := range terms {
			if len(text)-offset >= len(term) && strings.EqualFold(text[offset:offset+len(term)], term) {
				at = offset
				break
			}
		}
	}
	if at < 0 {
		at = 0
	}
	start := max(0, at-budget/4)
	for start > 0 && !utf8.RuneStart(text[start]) {
		start--
	}
	end := min(len(text), start+budget)
	for end > start && end < len(text) && !utf8.RuneStart(text[end]) {
		end--
	}
	return start, end
}
