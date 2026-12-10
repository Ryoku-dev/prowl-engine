package store

import (
	"context"
	"database/sql"
	"errors"
)

type OutputArtifact struct {
	ID         string `json:"id"`
	Scope      string `json:"scope"`
	Title      string `json:"title"`
	Body       string `json:"-"`
	Bytes      int    `json:"bytes"`
	Lines      int    `json:"lines"`
	Redactions int    `json:"redactions,omitempty"`
	Generation string `json:"generation,omitempty"`
	CreatedAt  int64  `json:"created_at"`
	ExpiresAt  int64  `json:"expires_at"`
}

func (s *Store) EnsureArtifacts(ctx context.Context) error {
	_, err := s.sql().ExecContext(ctx, `CREATE TABLE IF NOT EXISTS output_artifacts(id TEXT PRIMARY KEY,scope TEXT NOT NULL,title TEXT NOT NULL,body TEXT NOT NULL,bytes INTEGER NOT NULL,lines INTEGER NOT NULL,redactions INTEGER NOT NULL,generation TEXT NOT NULL,created_at INTEGER NOT NULL,expires_at INTEGER NOT NULL);
	CREATE INDEX IF NOT EXISTS output_artifacts_scope ON output_artifacts(scope,created_at);
	CREATE VIRTUAL TABLE IF NOT EXISTS output_artifacts_fts USING fts5(title,body,content='output_artifacts',content_rowid='rowid');
	CREATE TRIGGER IF NOT EXISTS output_artifacts_insert AFTER INSERT ON output_artifacts BEGIN INSERT INTO output_artifacts_fts(rowid,title,body) VALUES(new.rowid,new.title,new.body); END;
	CREATE TRIGGER IF NOT EXISTS output_artifacts_delete AFTER DELETE ON output_artifacts BEGIN INSERT INTO output_artifacts_fts(output_artifacts_fts,rowid,title,body) VALUES('delete',old.rowid,old.title,old.body); END;`)
	return err
}

func (s *Store) PutArtifact(ctx context.Context, artifact OutputArtifact, maxItems, maxBytes int) error {
	if err := s.EnsureArtifacts(ctx); err != nil {
		return err
	}
	if artifact.Bytes > maxBytes {
		return errors.New("output exceeds the artifact retention byte limit")
	}
	return s.writeTransaction(func(tx writeRunner) error {
		if _, err := tx.Exec(`DELETE FROM output_artifacts WHERE scope=? AND expires_at<=?`, artifact.Scope, artifact.CreatedAt); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT OR IGNORE INTO output_artifacts(id,scope,title,body,bytes,lines,redactions,generation,created_at,expires_at) VALUES(?,?,?,?,?,?,?,?,?,?)`, artifact.ID, artifact.Scope, artifact.Title, artifact.Body, artifact.Bytes, artifact.Lines, artifact.Redactions, artifact.Generation, artifact.CreatedAt, artifact.ExpiresAt); err != nil {
			return err
		}
		_, err := tx.Exec(`DELETE FROM output_artifacts WHERE id IN (SELECT id FROM (SELECT id,ROW_NUMBER() OVER (ORDER BY created_at DESC,id) AS position,SUM(bytes) OVER (ORDER BY created_at DESC,id) AS retained_bytes FROM output_artifacts WHERE scope=?) WHERE position>? OR retained_bytes>?)`, artifact.Scope, maxItems, maxBytes)
		return err
	})
}

func (s *Store) GetArtifact(ctx context.Context, scope, id string, now int64) (OutputArtifact, error) {
	if err := s.EnsureArtifacts(ctx); err != nil {
		return OutputArtifact{}, err
	}
	var artifact OutputArtifact
	err := s.sql().QueryRowContext(ctx, `SELECT id,scope,title,body,bytes,lines,redactions,generation,created_at,expires_at FROM output_artifacts WHERE id=? AND scope=? AND expires_at>?`, id, scope, now).Scan(&artifact.ID, &artifact.Scope, &artifact.Title, &artifact.Body, &artifact.Bytes, &artifact.Lines, &artifact.Redactions, &artifact.Generation, &artifact.CreatedAt, &artifact.ExpiresAt)
	return artifact, err
}

func (s *Store) SearchArtifacts(ctx context.Context, scope, question string, now int64, limit int) ([]OutputArtifact, error) {
	if err := s.EnsureArtifacts(ctx); err != nil {
		return nil, err
	}
	match := literalFTS(question)
	if match == "" {
		return []OutputArtifact{}, nil
	}
	rows, err := s.sql().QueryContext(ctx, `SELECT a.id,a.scope,a.title,snippet(output_artifacts_fts,1,'','', ' ... ',32),a.bytes,a.lines,a.redactions,a.generation,a.created_at,a.expires_at FROM output_artifacts_fts JOIN output_artifacts a ON a.rowid=output_artifacts_fts.rowid WHERE output_artifacts_fts MATCH ? AND a.scope=? AND a.expires_at>? ORDER BY bm25(output_artifacts_fts),a.created_at DESC,a.id LIMIT ?`, match, scope, now, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]OutputArtifact, 0)
	for rows.Next() {
		var a OutputArtifact
		if err := rows.Scan(&a.ID, &a.Scope, &a.Title, &a.Body, &a.Bytes, &a.Lines, &a.Redactions, &a.Generation, &a.CreatedAt, &a.ExpiresAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Store) PruneArtifacts(ctx context.Context, scope string, now int64, all bool) (int64, error) {
	if err := s.EnsureArtifacts(ctx); err != nil {
		return 0, err
	}
	if _, err := s.sql().ExecContext(ctx, `PRAGMA secure_delete=ON; INSERT INTO output_artifacts_fts(output_artifacts_fts,rank) VALUES('secure-delete',1)`); err != nil {
		return 0, err
	}
	result, err := s.sql().ExecContext(ctx, `DELETE FROM output_artifacts WHERE scope=? AND (? OR expires_at<=?)`, scope, all, now)
	if err != nil {
		return 0, err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return 0, err
	}
	var busy, frames, checkpointed int
	if err := s.db.QueryRowContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &frames, &checkpointed); err != nil && err != sql.ErrNoRows {
		return count, err
	}
	if busy != 0 {
		return count, errors.New("output deletion committed; an active reader prevents final WAL purge")
	}
	return count, nil
}
