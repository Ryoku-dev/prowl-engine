package brain

import (
	"context"
	"encoding/json"
	"path/filepath"

	"github.com/neur0map/prowl/internal/knowledge"
	"github.com/neur0map/prowl/internal/knowledge/okfv01"
	"github.com/neur0map/prowl/internal/learning"
)

func (c *Catalog) canCreateNotebook(b Binding, generation uint64) bool {
	if generation > 1 {
		return false
	}
	if _, defaultRegistry := c.registry.(workspaceRegistry); !defaultRegistry {
		return true
	}
	return b.MemoryRoot == filepath.Join(c.home, "notes", "projects", b.Owner.ProjectID, "worktrees", b.Owner.WorktreeID)
}

// A verified-at-acceptance event may drift before publication. Repair its
// finished intent, not Fold, so canonical Markdown never claims current proof
// from the earlier source snapshot. Counts and input-event identity stay fixed.
func (c *Catalog) repairStale(ctx context.Context, b Binding, p *publication, n *knowledge.Notebook, doc *knowledge.Document, raw []byte) (*knowledge.Document, []byte, error) {
	record := p.Memory.Record
	if record == nil {
		return doc, raw, nil
	}
	fresh := learning.RecordFreshness(*record, b.SourceRoot, c.now(), nil)
	if len(p.Memory.Evidence) > 0 {
		fresh = c.evidenceFreshness(ctx, p.Memory)
	}
	if !b.Available {
		fresh = "unavailable"
	}
	record.Freshness = fresh
	if fresh == "current" || record.Trust != "source-verified" {
		return doc, raw, nil
	}
	record.Trust = "observed"
	replacement, e := learning.RecordDocument(*record)
	if e != nil {
		return nil, nil, e
	}
	replacement.Prowl.Confidence = "unverified"
	replacement.Prowl.Related = doc.Prowl.Related
	replacementRaw, e := (okfv01.Codec{}).Marshal(replacement)
	if e != nil {
		return nil, nil, e
	}
	if e = validateBytes(replacementRaw); e != nil {
		return nil, nil, e
	}
	p.Document = replacementRaw
	p.WrittenHash = hash(raw)
	intent, e := json.Marshal(p)
	if e != nil {
		return nil, nil, e
	}
	if _, e = c.db.ExecContext(ctx, `UPDATE brain_memory_notes_pending SET data=? WHERE ref=?`, intent, p.Memory.Ref.String()); e != nil {
		return nil, nil, e
	}
	if _, e = n.Upsert(ctx, knowledge.NotebookNote{Path: p.Memory.Note.Path, Kind: p.Memory.Kind, Document: replacement}); e != nil {
		return nil, nil, e
	}
	return readCanonical(ctx, b, p.Memory.Note.Path)
}
func (c *Catalog) discardConflictingIntent(ctx context.Context, p publication) error {
	tx, e := c.db.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	for _, q := range []string{`DELETE FROM brain_memory_notes_pending WHERE ref=?`, `DELETE FROM brain_memory_search WHERE ref=?`, `DELETE FROM brain_memory_fts WHERE ref=?`, `DELETE FROM brain_memory_vectors WHERE ref=?`} {
		if _, e = tx.ExecContext(ctx, q, p.Memory.Ref.String()); e != nil {
			return e
		}
	}
	if _, e = tx.ExecContext(ctx, `UPDATE brain_memory_records SET state='conflict' WHERE ref=?`, p.Memory.Ref.String()); e != nil {
		return e
	}
	if p.Event != "" {
		if _, e = tx.ExecContext(ctx, `UPDATE brain_memory_events SET state='applied' WHERE key=?`, p.Event); e != nil {
			return e
		}
		if _, e = tx.ExecContext(ctx, `UPDATE brain_memory_event_keys SET state='ignored',refs='[]' WHERE key=?`, p.Event); e != nil {
			return e
		}
	}
	return tx.Commit()
}
