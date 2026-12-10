package brain

import (
	"context"
	"encoding/json"
	"os"

	"github.com/neur0map/prowl/internal/boundedio"
	"github.com/neur0map/prowl/internal/knowledge"
)

func canonicalSize(b Binding, path string) (int64, error) {
	root, e := os.OpenRoot(b.MemoryRoot)
	if e != nil {
		return 0, e
	}
	defer root.Close()
	f, e := boundedio.OpenRegularNoFollow(root, path)
	if e != nil {
		return 0, e
	}
	defer f.Close()
	info, e := f.Stat()
	if e != nil {
		return 0, e
	}
	return info.Size(), nil
}

// Recheck every transitive origin after canonical reads, so policy revocation
// cannot be defeated by a previously materialized ranking relation.
func (c *Catalog) originsAllowed(ctx context.Context, m Memory, snapshot map[Owner]Binding) bool {
	tx, e := c.db.BeginTx(ctx, nil)
	if e != nil {
		return false
	}
	defer tx.Rollback()
	rows, e := tx.QueryContext(ctx, `WITH RECURSIVE ancestors(ref) AS (SELECT parent FROM brain_memory_lineage WHERE child=? UNION SELECT l.parent FROM brain_memory_lineage l JOIN ancestors a ON l.child=a.ref) SELECT r.data FROM ancestors a JOIN brain_memory_records r ON r.ref=a.ref`, m.Ref.String())
	if e != nil {
		return false
	}
	owners := map[Owner]bool{m.Ref.Owner: false}
	for rows.Next() {
		var raw []byte
		if e = rows.Scan(&raw); e != nil {
			rows.Close()
			return false
		}
		var parent Memory
		if e = json.Unmarshal(raw, &parent); e != nil {
			rows.Close()
			return false
		}
		owners[parent.Ref.Owner] = true
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return false
	}
	for _, evidence := range m.Evidence {
		if evidence.Origin.Owner != m.Ref.Owner {
			owners[evidence.Origin.Owner] = true
		}
	}
	var version uint64
	var state string
	if e = tx.QueryRowContext(ctx, `SELECT version,state FROM brain_memory_records WHERE ref=?`, m.Ref.String()).Scan(&version, &state); e != nil || state != "active" || version != m.Version {
		return false
	}
	for owner, sharing := range owners {
		b, e := c.registry.LookupTx(ctx, tx, owner)
		if e != nil || !allowed(b) || sharing && !b.Policy.ShareReusable {
			return false
		}
		if old, ok := snapshot[owner]; ok && old.PolicyVersion != b.PolicyVersion {
			return false
		}
		if m.Scope == ScopeReusable && (!b.Policy.ShareReusable || !allowed(b)) {
			return false
		}
	}
	return true
}
func (c *Catalog) evidenceFreshness(ctx context.Context, m Memory) string {
	if len(m.Evidence) == 0 {
		return "unverified"
	}
	for _, evidence := range m.Evidence {
		b, e := c.binding(ctx, evidence.Origin.Owner)
		if e != nil || !b.Available {
			return "unavailable"
		}
		a := evidence.Anchor
		check := knowledge.CheckAnchor(b.SourceRoot, knowledge.Anchor{Path: a.Path, LineStart: a.LineStart, LineEnd: a.LineEnd, ContentHash: a.ContentHash, Symbol: a.Symbol})
		if check.Status != knowledge.AnchorCurrent {
			return "stale"
		}
	}
	return "current"
}
