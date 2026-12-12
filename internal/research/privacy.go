package research

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"github.com/neur0map/prowl/internal/brain"
)

func (s *Store) Forget(ctx context.Context, req ForgetRequest) (ForgetResult, error) {
	if len(req.IDs) == 0 || len(req.IDs) > 64 {
		return ForgetResult{}, ErrInvalid
	}
	for _, id := range req.IDs {
		if !idValid(id) {
			return ForgetResult{}, ErrInvalid
		}
	}
	return s.purge(ctx, req.Access, req.IDs, false)
}

// Clear invalidates all outstanding tickets in the exact owner/session scope,
// even if the scope currently holds no records. Deleted sources remain blocked.
// Privacy deletion is permitted while memory is off; it grants no text access.
func (s *Store) Clear(ctx context.Context, a Access) (ForgetResult, error) {
	return s.purge(ctx, a, nil, true)
}

func (s *Store) purge(ctx context.Context, a Access, roots []string, all bool) (ForgetResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out ForgetResult
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	if _, err = s.gate(ctx, tx, a, true); err != nil {
		return out, err
	}
	scope := scopeKey(a)
	if all {
		if _, err = s.generation(ctx, tx, scope); err != nil {
			return out, err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE research_scopes SET generation=generation+1 WHERE scope=?`, scope); err != nil {
			return out, err
		}
		rows, e := tx.QueryContext(ctx, `SELECT id FROM research_records WHERE scope=? UNION SELECT parent FROM research_lessons WHERE scope=? UNION SELECT parent FROM research_promotions WHERE scope=?`, scope, scope, scope)
		if e != nil {
			return out, e
		}
		for rows.Next() {
			var id string
			if e = rows.Scan(&id); e != nil {
				rows.Close()
				return out, e
			}
			roots = append(roots, id)
		}
		e = rows.Err()
		rows.Close()
		if e != nil {
			return out, e
		}
	}
	ids := map[string]bool{}
	for _, root := range roots {
		if all {
			ids[root] = true
			continue
		}
		rows, e := tx.QueryContext(ctx, `WITH RECURSIVE descendants(id) AS (SELECT ? UNION SELECT e.child FROM research_edges e JOIN descendants d ON e.parent=d.id WHERE e.scope=?) SELECT id FROM descendants`, root, scope)
		if e != nil {
			return out, e
		}
		for rows.Next() {
			var id string
			if e = rows.Scan(&id); e != nil {
				rows.Close()
				return out, e
			}
			ids[id] = true
		}
		e = rows.Err()
		rows.Close()
		if e != nil {
			return out, e
		}
	}
	for id := range ids {
		keys := []string{"id:" + id}
		var source string
		var metadata []byte
		e := tx.QueryRowContext(ctx, `SELECT source_key,metadata FROM research_records WHERE id=? AND scope=?`, id, scope).Scan(&source, &metadata)
		if e == nil {
			var r Record
			if e = json.Unmarshal(metadata, &r); e != nil {
				return out, e
			}
			keys = append(keys, "source:"+source)
			if r.Provenance.RequestedURL != "" {
				keys = append(keys, "request:"+digest(r.Provenance.Producer, r.Provenance.RequestedURL))
			}
			if r.RawBytes > 0 {
				keys = append(keys, "raw:"+r.RawHash)
			}
			if r.TextBytes > 0 {
				keys = append(keys, "text:"+r.TextHash)
			}
		} else if !errors.Is(e, sql.ErrNoRows) {
			return out, e
		}
		for _, key := range keys {
			if err = s.barrier(ctx, tx, scope, key); err != nil {
				return out, err
			}
		}
		result, e := tx.ExecContext(ctx, `DELETE FROM research_records WHERE id=? AND scope=?`, id, scope)
		if e != nil {
			return out, e
		}
		n, e := result.RowsAffected()
		if e != nil {
			return out, e
		}
		out.Deleted += int(n)
		if n > 0 {
			if _, err = tx.ExecContext(ctx, `DELETE FROM research_fts WHERE id=?`, id); err != nil {
				return out, err
			}
		}
		if _, err = tx.ExecContext(ctx, `DELETE FROM research_edges WHERE scope=? AND (child=? OR parent=?)`, scope, id, id); err != nil {
			return out, err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE research_lessons SET pending=1 WHERE scope=? AND parent=?`, scope, id); err != nil {
			return out, err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE research_promotions SET pending=1 WHERE scope=? AND parent=?`, scope, id); err != nil {
			return out, err
		}
	}
	if err = tx.Commit(); err != nil {
		return out, err
	}
	return s.retryPurgeLocked(ctx, a, out)
}

func (s *Store) barrier(ctx context.Context, tx *sql.Tx, scope, key string) error {
	var exists int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM research_barriers WHERE scope=? AND key=?`, scope, key).Scan(&exists); err != nil {
		return err
	}
	if exists > 0 {
		return nil
	}
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM research_barriers)+(SELECT count(*) FROM research_scopes)`).Scan(&n); err != nil {
		return err
	}
	if n >= s.retention.MaxBarriers {
		// Saturation must never prevent deletion or discard a replay barrier. Seal
		// future ingress in this scope without deleting unrelated retained records.
		_, err := tx.ExecContext(ctx, `UPDATE research_scopes SET sealed=1 WHERE scope=?`, scope)
		return err
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO research_barriers(scope,key) VALUES(?,?)`, scope, key)
	return err
}

// RetryPurge finishes only previously selected canonical brain descendants. It
// never enumerates a vault or resurrects an observation to discover its ref.
func (s *Store) RetryPurge(ctx context.Context, a Access) (ForgetResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.retryPurgeLocked(ctx, a, ForgetResult{})
}

func (s *Store) retryPurgeLocked(ctx context.Context, a Access, out ForgetResult) (ForgetResult, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	if _, err = s.gate(ctx, tx, a, true); err != nil {
		return out, err
	}
	scope := scopeKey(a)
	rows, err := tx.QueryContext(ctx, `SELECT DISTINCT topic FROM research_promotions WHERE scope=? AND pending=1`, scope)
	if err != nil {
		return out, err
	}
	var topics []string
	for rows.Next() {
		var topic string
		if err = rows.Scan(&topic); err != nil {
			rows.Close()
			return out, err
		}
		topics = append(topics, topic)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return out, err
	}
	rows, err = tx.QueryContext(ctx, `SELECT DISTINCT ref FROM research_lessons WHERE scope=? AND pending=1`, scope)
	if err != nil {
		return out, err
	}
	var refs []brain.Ref
	for rows.Next() {
		var text string
		if err = rows.Scan(&text); err != nil {
			rows.Close()
			return out, err
		}
		ref, e := brain.ParseRef(text)
		if e != nil {
			rows.Close()
			return out, e
		}
		refs = append(refs, ref)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return out, err
	}
	receipts, err := loadPurgeReceipts(ctx, tx, scope)
	if err != nil {
		return out, err
	}
	if err = tx.Commit(); err != nil {
		return out, err
	}
	if len(refs) == 0 && len(topics) == 0 && len(receipts) == 0 {
		return out, nil
	}
	out.Pending = true
	catalog, err := brain.Open(ctx, brain.Options{Home: s.home, Create: true, Registry: s.registry, Now: s.now})
	if err != nil {
		return out, err
	}
	defer catalog.Close()
	active, completed := map[string]bool{}, map[string]bool{}
	for _, receipt := range receipts {
		result, e := catalog.RetryPurge(ctx, receipt.operation)
		out.Preserved = append(out.Preserved, result.Preserved...)
		out.Lessons = append(out.Lessons, receipt.refs...)
		if result.Purge == brain.PurgeComplete {
			if err = s.finishPurgeReceipt(ctx, a, receipt.operation, receipt.refs); err != nil {
				return out, err
			}
			for _, ref := range receipt.refs {
				completed[ref.String()] = true
			}
		} else {
			out.Operations = append(out.Operations, receipt.operation)
			for _, ref := range receipt.refs {
				active[ref.String()] = true
			}
		}
		if e != nil {
			return out, e
		}
	}
	// An interrupted promotion may have published before saving its returned ref.
	// Resolve each dedicated topic once, never replaying or inventing an event.
	for _, topic := range topics {
		recalled, e := catalog.Recall(ctx, brain.RecallRequest{Access: brain.Access{Current: a.Owner, SessionID: a.SessionID}, Query: strings.TrimPrefix(topic, "research correspondence "), Limit: 64, ResponseBytes: 1 << 20, IncludeStale: true})
		if e != nil {
			return out, e
		}
		found := false
		for _, m := range recalled.Memories {
			if m.Record != nil && m.Record.Topic == topic && m.Ref.Owner == a.Owner {
				found = true
				refs = append(refs, m.Ref)
				if _, err = s.db.ExecContext(ctx, `INSERT OR IGNORE INTO research_lessons(scope,parent,ref,pending) SELECT scope,parent,?,1 FROM research_promotions WHERE scope=? AND topic=? AND pending=1`, m.Ref.String(), scope, topic); err != nil {
					return out, err
				}
			}
		}
		if found {
			if _, err = s.db.ExecContext(ctx, `DELETE FROM research_promotions WHERE scope=? AND topic=?`, scope, topic); err != nil {
				return out, err
			}
		}
	}
	unique := map[string]bool{}
	var selected []brain.Ref
	for _, ref := range refs {
		key := ref.String()
		if !unique[key] && !active[key] && !completed[key] {
			unique[key] = true
			selected = append(selected, ref)
		}
	}
	// Canonical Forget has a finite envelope; never exceed it for a large scope.
	for start := 0; start < len(selected); start += 64 {
		group := selected[start:min(start+64, len(selected))]
		result, e := catalog.Forget(ctx, brain.ForgetRequest{Access: brain.Access{Current: a.Owner, SessionID: a.SessionID}, Refs: group})
		out.Lessons = append(out.Lessons, group...)
		out.Preserved = append(out.Preserved, result.Preserved...)
		if result.Purge == brain.PurgeComplete {
			if err = s.finishPurgeReceipt(ctx, a, "", group); err != nil {
				return out, err
			}
		} else if result.OperationID != "" {
			out.Operations = append(out.Operations, result.OperationID)
			if err = s.savePurgeReceipt(ctx, a, result.OperationID, group); err != nil {
				return out, errors.Join(e, err)
			}
		}
		if e != nil {
			return out, e
		}
	}
	var remaining int
	if err = s.db.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM research_lessons WHERE scope=? AND pending=1)+(SELECT count(*) FROM research_promotions WHERE scope=? AND pending=1)+(SELECT count(*) FROM research_purges WHERE scope=?)`, scope, scope, scope).Scan(&remaining); err != nil {
		return out, err
	}
	out.Pending = remaining != 0
	return out, nil
}

func lessonTopic(id string) string { return "research correspondence " + id }
