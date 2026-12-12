package research

import (
	"context"
	"database/sql"
	"encoding/json"
)

// pruneScope removes expired/stale evidence and its derived projections in the
// already-authorized exact session. Orphaned lineage never remains readable.
func (s *Store) pruneScope(ctx context.Context, tx *sql.Tx, a Access, policy uint64) (int, error) {
	scope := scopeKey(a)
	rows, err := tx.QueryContext(ctx, `WITH RECURSIVE invalid(id) AS (
 SELECT id FROM research_records WHERE scope=? AND (expires<=? OR policy<>?)
 UNION SELECT e.child FROM research_edges e WHERE e.scope=? AND NOT EXISTS(SELECT 1 FROM research_records p WHERE p.id=e.parent AND p.scope=e.scope)
 UNION SELECT e.child FROM research_edges e JOIN invalid i ON e.parent=i.id WHERE e.scope=?
 ) SELECT id FROM invalid`, scope, s.now().UnixNano(), policy, scope, scope)
	if err != nil {
		return 0, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return 0, err
		}
		ids = append(ids, id)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return 0, err
	}
	for _, id := range ids {
		if err = deleteRecord(ctx, tx, id); err != nil {
			return 0, err
		}
	}
	return len(ids), nil
}

func descendantIDs(ctx context.Context, tx *sql.Tx, scope, id string) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `WITH RECURSIVE descendants(id) AS (SELECT ? UNION SELECT e.child FROM research_edges e JOIN descendants d ON e.parent=d.id WHERE e.scope=?) SELECT id FROM descendants`, id, scope)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var value string
		if err = rows.Scan(&value); err != nil {
			return nil, err
		}
		ids = append(ids, value)
	}
	return ids, rows.Err()
}

func dependencyIDs(ctx context.Context, tx *sql.Tx, scope, id string) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `WITH RECURSIVE dependencies(id) AS (SELECT ? UNION SELECT e.parent FROM research_edges e JOIN dependencies d ON e.child=d.id WHERE e.scope=?) SELECT id FROM dependencies`, id, scope)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var value string
		if err = rows.Scan(&value); err != nil {
			return nil, err
		}
		ids = append(ids, value)
	}
	return ids, rows.Err()
}

func (s *Store) updateMetadata(ctx context.Context, tx *sql.Tx, r Record) error {
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	size := int64(len(data) + r.RawBytes + r.TextBytes)
	if len(data) > 64<<10 || size > s.retention.MaxRecordBytes {
		return ErrCapacity
	}
	var used, previous int64
	if err = tx.QueryRowContext(ctx, `SELECT coalesce(sum(bytes),0),coalesce(max(CASE WHEN id=? THEN bytes END),0) FROM research_records`, r.ID).Scan(&used, &previous); err != nil {
		return err
	}
	if used-previous+size > s.retention.MaxBytes {
		return ErrCapacity
	}
	_, err = tx.ExecContext(ctx, `UPDATE research_records SET bytes=?,metadata=?,checked=? WHERE id=?`, size, data, r.CheckedAt.UnixNano(), r.ID)
	return err
}
