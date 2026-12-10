package brain

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/neur0map/prowl/internal/learning"
)

func (c *Catalog) concept(r *learning.Record) string {
	if r == nil {
		return ""
	}
	normalize := func(s string) string { return strings.Join(strings.Fields(strings.ToLower(s)), " ") }
	return c.digest("recipe-concept", r.Kind, normalize(r.Topic), normalize(r.Content))
}

// Only current, successful/helpful evidence from currently sharing owners is
// considered, before the finite source limit. No learner transition is invented.
func (c *Catalog) recipeSources(ctx context.Context, parent Memory) ([]Memory, error) {
	tx, e := c.db.BeginTx(ctx, nil)
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	cte, args, bindings, e := c.eligibility(ctx, tx, Access{Current: parent.Ref.Owner, Selection: Selection{Mode: SelectAll}}, false, false)
	if e != nil {
		return nil, e
	}
	args = append(args, c.concept(parent.Record))
	rows, e := tx.QueryContext(ctx, cte+`SELECT r.data FROM eligible r JOIN brain_memory_concepts c ON c.ref=r.ref JOIN owners o ON o.project=r.project AND o.worktree=r.worktree WHERE r.scope='project' AND o.sharing=1 AND c.concept=? AND json_extract(r.data,'$.Record.observations')>=2 AND json_extract(r.data,'$.Record.helpful')>=1 ORDER BY r.ref LIMIT 64`, args...)
	if e != nil {
		return nil, e
	}
	var candidates []Memory
	for rows.Next() {
		var raw []byte
		if e = rows.Scan(&raw); e != nil {
			rows.Close()
			return nil, e
		}
		var m Memory
		if e = json.Unmarshal(raw, &m); e != nil {
			rows.Close()
			return nil, e
		}
		candidates = append(candidates, m)
	}
	e = rows.Err()
	rows.Close()
	tx.Rollback()
	if e != nil {
		return nil, e
	}
	out := make([]Memory, 0, len(candidates))
	for _, m := range candidates {
		b := bindings[m.Ref.Owner]
		m, e = c.canonical(ctx, b, m)
		if e != nil || m.Record == nil || m.Record.Freshness != "current" || !c.originsAllowed(ctx, m, bindings) {
			continue
		}
		m.Document = nil
		out = append(out, m)
	}
	return out, nil
}
