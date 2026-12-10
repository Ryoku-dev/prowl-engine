package brain

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
)

// Status reports scoped metadata only; it never opens a notebook or source index.
type Status struct {
	Owner                                                                      Owner
	Enabled                                                                    bool
	Automatic, Durable, Verified, Provisional, Expired, Stale, Pending, Events int
	EventBytes                                                                 int64
}

func (c *Catalog) Status(ctx context.Context, a Access) (Status, error) {
	result := Status{Owner: a.Current}
	bindings, e := c.selected(ctx, a.Current, a.Selection)
	if e != nil {
		return result, e
	}
	for _, b := range bindings {
		if !allowed(b) && b.Owner != a.Current {
			continue
		}
		result.Enabled = result.Enabled || allowed(b)
		var automatic, durable, verified, provisional, expired, stale, pending int
		e = c.db.QueryRowContext(ctx, `SELECT coalesce(sum(kind='automatic'),0),coalesce(sum(kind='durable'),0),coalesce(sum(status='verified'),0),coalesce(sum(status='provisional' OR status='observed'),0),coalesce(sum(expires>0 AND expires<=?),0),coalesce(sum(freshness IN ('stale','unavailable')),0),coalesce(sum(state='pending'),0) FROM brain_memory_records WHERE project=? AND worktree=? AND (scope<>'session' OR (project=? AND worktree=? AND session<>'' AND session=?)) AND (scope<>'reusable' OR ?=1)`, c.now().UnixNano(), b.Owner.ProjectID, b.Owner.WorktreeID, a.Current.ProjectID, a.Current.WorktreeID, a.SessionID, boolInt(a.IncludeReusable && b.Policy.ShareReusable)).Scan(&automatic, &durable, &verified, &provisional, &expired, &stale, &pending)
		if e != nil {
			return result, e
		}
		result.Automatic += automatic
		result.Durable += durable
		result.Verified += verified
		result.Provisional += provisional
		result.Expired += expired
		result.Stale += stale
		result.Pending += pending
		var events int
		var eventBytes int64
		e = c.db.QueryRowContext(ctx, `SELECT count(*),coalesce(sum(length(payload)),0) FROM brain_memory_events WHERE project=? AND worktree=? AND (scope<>'session' OR (project=? AND worktree=? AND session<>'' AND session=?))`, b.Owner.ProjectID, b.Owner.WorktreeID, a.Current.ProjectID, a.Current.WorktreeID, a.SessionID).Scan(&events, &eventBytes)
		if e != nil {
			return result, e
		}
		result.Events += events
		result.EventBytes += eventBytes
	}
	return result, nil
}
func (c *Catalog) forgetSelection(ctx context.Context, req ForgetRequest) ([]Ref, error) {
	if !req.All && strings.TrimSpace(req.Topic) == "" && !req.Secrets {
		return nil, ErrInvalid
	}
	if len(req.Topic) > 4096 || validateBytes([]byte(req.Topic)) != nil {
		return nil, ErrInvalid
	}
	bindings, e := c.selected(ctx, req.Access.Current, req.Access.Selection)
	if e != nil {
		return nil, e
	}
	refs := append([]Ref(nil), req.Refs...)
	seen := map[Ref]bool{}
	for _, r := range refs {
		seen[r] = true
	}
	for _, b := range bindings {
		rows, e := c.db.QueryContext(ctx, `SELECT ref,scope,session,topic,data FROM brain_memory_records WHERE project=? AND worktree=? AND kind='automatic' ORDER BY ref`, b.Owner.ProjectID, b.Owner.WorktreeID)
		if e != nil {
			return nil, e
		}
		type candidate struct {
			ref            Ref
			scope          Scope
			session, topic string
			data           []byte
		}
		var candidates []candidate
		for rows.Next() {
			var x candidate
			var ref string
			if e = rows.Scan(&ref, &x.scope, &x.session, &x.topic, &x.data); e != nil {
				rows.Close()
				return nil, e
			}
			x.ref, e = ParseRef(ref)
			if e != nil {
				rows.Close()
				return nil, e
			}
			candidates = append(candidates, x)
		}
		e = rows.Err()
		rows.Close()
		if e != nil {
			return nil, e
		}
		for _, x := range candidates {
			if !req.AllSessions && x.scope == ScopeSession && (x.ref.Owner != req.Access.Current || x.session == "" || x.session != req.Access.SessionID) {
				continue
			}
			match := req.All
			if req.Topic != "" {
				session := ""
				if x.scope == ScopeSession {
					session = x.session
				}
				match = match || x.topic == c.topic(b.Owner, x.scope, session, req.Topic)
			}
			if req.Secrets && !match {
				var m Memory
				if e = json.Unmarshal(x.data, &m); e != nil {
					return nil, e
				}
				_, _, e = readCanonical(ctx, b, m.Note.Path)
				match = errors.Is(e, errSecret)
			}
			if match && !seen[x.ref] {
				refs = append(refs, x.ref)
				seen[x.ref] = true
			}
		}
	}
	return refs, nil
}
func (c *Catalog) exportSelection(ctx context.Context, a Access) ([]Ref, error) {
	tx, e := c.db.BeginTx(ctx, nil)
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	cte, args, _, e := c.eligibility(ctx, tx, a, true, false)
	if e != nil {
		return nil, e
	}
	rows, e := tx.QueryContext(ctx, cte+`SELECT r.ref FROM eligible r JOIN owners o ON o.project=r.project AND o.worktree=r.worktree WHERE o.selected=1 ORDER BY r.ref`, args...)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	var refs []Ref
	for rows.Next() {
		var text string
		if e = rows.Scan(&text); e != nil {
			return nil, e
		}
		ref, e := ParseRef(text)
		if e != nil {
			return nil, e
		}
		refs = append(refs, ref)
	}
	return refs, rows.Err()
}

// All transient seed state is connection-local and held in the caller's short
// transaction, avoiding SQLite parameter limits for explicit broad cleanup.
type rowsQuerier interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func (c *Catalog) affectedFrom(ctx context.Context, q rowsQuerier, refs []Ref) ([]Memory, error) {
	if _, e := q.ExecContext(ctx, `CREATE TEMP TABLE IF NOT EXISTS brain_memory_forget_seeds(ref TEXT PRIMARY KEY);DELETE FROM brain_memory_forget_seeds`); e != nil {
		return nil, e
	}
	for _, ref := range refs {
		if _, e := q.ExecContext(ctx, `INSERT OR IGNORE INTO brain_memory_forget_seeds VALUES(?)`, ref.String()); e != nil {
			return nil, e
		}
	}
	rows, e := q.QueryContext(ctx, `WITH RECURSIVE affected(ref) AS (SELECT ref FROM brain_memory_forget_seeds UNION SELECT l.child FROM brain_memory_lineage l JOIN affected a ON l.parent=a.ref UNION SELECT y.ref FROM brain_memory_event_outputs x JOIN affected a ON x.ref=a.ref JOIN brain_memory_event_outputs y ON y.event=x.event) SELECT r.data FROM brain_memory_records r JOIN affected a ON a.ref=r.ref ORDER BY r.project,r.worktree,r.ref`)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	var out []Memory
	for rows.Next() {
		var raw []byte
		if e = rows.Scan(&raw); e != nil {
			return nil, e
		}
		var m Memory
		if e = json.Unmarshal(raw, &m); e != nil {
			return nil, e
		}
		out = append(out, m)
	}
	return out, rows.Err()
}
