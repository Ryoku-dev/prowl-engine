package research

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/neur0map/prowl/internal/brain"
)

type purgeReceipt struct {
	operation string
	refs      []brain.Ref
}

func loadPurgeReceipts(ctx context.Context, tx *sql.Tx, scope string) ([]purgeReceipt, error) {
	rows, err := tx.QueryContext(ctx, `SELECT operation,refs FROM research_purges WHERE scope=? ORDER BY operation`, scope)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var receipts []purgeReceipt
	for rows.Next() {
		var receipt purgeReceipt
		var data []byte
		if err = rows.Scan(&receipt.operation, &data); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(data, &receipt.refs); err != nil {
			return nil, err
		}
		receipts = append(receipts, receipt)
	}
	return receipts, rows.Err()
}

func (s *Store) savePurgeReceipt(ctx context.Context, a Access, operation string, refs []brain.Ref) error {
	// The canonical deletion may already have committed when request cancellation
	// arrives. Retain its recovery ID with a bounded local-only cleanup context.
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
	defer cancel()
	tx, err := s.db.BeginTx(cleanup, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = s.gate(cleanup, tx, a, true); err != nil {
		return err
	}
	data, err := json.Marshal(refs)
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(cleanup, `INSERT OR IGNORE INTO research_purges(scope,operation,refs) VALUES(?,?,?)`, scopeKey(a), operation, data); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) finishPurgeReceipt(ctx context.Context, a Access, operation string, refs []brain.Ref) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = s.gate(ctx, tx, a, true); err != nil {
		return err
	}
	for _, ref := range refs {
		if _, err = tx.ExecContext(ctx, `DELETE FROM research_lessons WHERE scope=? AND ref=?`, scopeKey(a), ref.String()); err != nil {
			return err
		}
	}
	if operation != "" {
		if _, err = tx.ExecContext(ctx, `DELETE FROM research_purges WHERE scope=? AND operation=?`, scopeKey(a), operation); err != nil {
			return err
		}
	}
	return tx.Commit()
}
