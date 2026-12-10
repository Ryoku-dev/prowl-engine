package learning

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"time"

	"github.com/neur0map/prowl/internal/knowledge"
	"github.com/neur0map/prowl/internal/knowledge/okfv01"
	"github.com/neur0map/prowl/internal/parse/extract"
	"gopkg.in/yaml.v3"
)

// RecordDocument renders deterministic generated Markdown without persistence.
func RecordDocument(record Record) (*knowledge.Document, error) {
	encoded, err := json.Marshal(record)
	if err != nil {
		return nil, err
	}
	var metadata map[string]any
	if err := json.Unmarshal(encoded, &metadata); err != nil {
		return nil, err
	}
	anchors := make([]map[string]any, 0, len(record.Evidence))
	for _, e := range record.Evidence {
		anchors = append(anchors, map[string]any{"path": e.Path, "line_start": e.LineStart, "line_end": e.LineEnd, "content_hash": e.ContentHash, "symbol": e.Symbol})
	}
	confidence := "unverified"
	if record.Status == "verified" {
		confidence = "verified"
	}
	header := map[string]any{"type": "Playbook", "title": record.Summary, "description": record.Summary, "tags": []string{"automatic", record.Kind}, "timestamp": record.UpdatedAt, "prowl": map[string]any{"id": record.ID, "status": record.Status, "confidence": confidence, "source": "automatic", "anchors": anchors, "automatic": metadata}}
	frontmatter, err := yaml.Marshal(header)
	if err != nil {
		return nil, err
	}
	return (okfv01.Codec{}).Parse(record.Path, append(append([]byte("---\n"), frontmatter...), []byte("---\n\n"+record.Content+"\n")...))
}

// DecodeAutomaticDocument is the strict import seam. The caller supplies only
// aliases already bound to the same owner; an arbitrary automatic marker is not
// permission to adopt human/accepted or externally edited knowledge.
func DecodeAutomaticDocument(doc *knowledge.Document, scopes []string) (Record, bool) {
	record, ok := AutomaticRecord(doc)
	if !ok || record.Path != "learned/"+record.ID+".md" || filepath.ToSlash(doc.Path) != record.Path {
		return Record{}, false
	}
	owned := false
	for _, scope := range scopes {
		if scope != "" && record.Scope == scope {
			owned = true
			break
		}
	}
	if !owned || !validAutomaticRecord(record) {
		return Record{}, false
	}
	expected, err := RecordDocument(record)
	if err != nil {
		return Record{}, false
	}
	codec := okfv01.Codec{}
	actualBytes, err := codec.Marshal(doc)
	if err != nil {
		return Record{}, false
	}
	expectedBytes, err := codec.Marshal(expected)
	if err != nil || !bytes.Equal(actualBytes, expectedBytes) {
		return Record{}, false
	}
	return record, true
}

func validAutomaticRecord(record Record) bool {
	if record.Observations < 1 || record.Helpful < 0 || len(record.Evidence) > 8 {
		return false
	}
	for _, field := range []string{record.Topic, record.Kind, record.Status, record.Trust, record.Scope, record.Session, record.Summary, record.Content, record.Supersedes, record.LastFailure, record.LastEvent, record.Freshness, record.Path} {
		if validateText(field) != nil {
			return false
		}
	}
	switch record.Kind {
	case "correction", "tool_result", "feedback", "handoff", "query", "lesson":
	default:
		return false
	}
	switch record.Status {
	case "provisional", "observed", "verified", "contested", "superseded":
	default:
		return false
	}
	switch record.Trust {
	case "agent-suggestion", "user-reported", "tool-observed", "source-verified":
	default:
		return false
	}
	for _, timestamp := range []string{record.CreatedAt, record.UpdatedAt, record.ExpiresAt} {
		if _, err := time.Parse(time.RFC3339, timestamp); err != nil {
			return false
		}
	}
	if record.Supersedes != "" && !validID(record.Supersedes) {
		return false
	}
	for _, e := range record.Evidence {
		if validateText(e.Path) != nil || validateText(e.Symbol) != nil || validateText(e.ContentHash) != nil {
			return false
		}
		path := filepath.ToSlash(filepath.Clean(e.Path))
		if path != e.Path || path == "." || path == ".." || filepath.IsAbs(path) || len(path) >= 3 && path[:3] == "../" {
			return false
		}
		if e.LineStart < 1 || e.LineEnd < e.LineStart || !validEvidenceHash(e.ContentHash) {
			return false
		}
	}
	return true
}

// RecordFreshness rechecks against the origin's current bound source root, not
// the requesting checkout or a historical captured location. Missing/unavailable
// sources are stale; expiration is independent of source availability.
func RecordFreshness(record Record, sourceRoot string, now time.Time, resolve knowledge.SymbolResolver) string {
	if record.ExpiresAt != "" {
		expiry, err := time.Parse(time.RFC3339, record.ExpiresAt)
		if err != nil || !now.Before(expiry) {
			return "expired"
		}
	}
	if len(record.Evidence) == 0 {
		return "unverified"
	}
	if resolve == nil {
		resolve = extract.SymbolRange
	}
	for _, e := range record.Evidence {
		check := knowledge.CheckAnchorResolved(sourceRoot, knowledge.Anchor{Path: e.Path, LineStart: e.LineStart, LineEnd: e.LineEnd, Symbol: e.Symbol, ContentHash: e.ContentHash}, resolve)
		if check.Status != knowledge.AnchorCurrent && check.Status != knowledge.AnchorMoved {
			return "stale"
		}
	}
	return "current"
}
