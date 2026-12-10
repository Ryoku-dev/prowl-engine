package store

import (
	"context"
	"errors"
)

// WithLocalMutation serializes canonical local sidecar updates using the same
// SQLite writer lock as their derived projections. fn must not open another
// write transaction; it owns only rooted, atomic sidecar-file mutations.
func (s *Store) WithLocalMutation(ctx context.Context, name string, fn func() error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.tx != nil {
		return errors.New("local sidecar mutation requires a primary store connection")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "INSERT INTO meta(key,value) VALUES(?, '1') ON CONFLICT(key) DO UPDATE SET value=excluded.value", "local_mutation:"+name); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := fn(); err != nil {
		return err
	}
	return tx.Commit()
}
