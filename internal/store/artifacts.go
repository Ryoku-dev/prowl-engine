package store

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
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

// BindArtifactOwner claims one managed worktree for this index's retained output.
// This receipt prevents a long-lived transport from reusing its old database
// after the source path has been replaced by a different project.
func (s *Store) BindArtifactOwner(ctx context.Context, scope string) error {
	if scope == "" {
		return errors.New("output artifacts require an explicit owner")
	}
	tx := s.tx
	var err error
	if tx == nil {
		tx, err = s.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
	}
	if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO meta(key,value) VALUES('output_artifact_owner',?)`, scope); err != nil {
		return err
	}
	var owner string
	if err := tx.QueryRowContext(ctx, `SELECT value FROM meta WHERE key='output_artifact_owner'`).Scan(&owner); err != nil {
		return err
	}
	if owner != scope {
		return errors.New("output artifact store belongs to another project or worktree")
	}
	if s.tx == nil {
		return tx.Commit()
	}
	return nil
}

func (s *Store) PutArtifact(ctx context.Context, artifact OutputArtifact, maxItems, maxBytes int) error {
	return s.PutArtifactScopes(ctx, []string{artifact.Scope}, artifact, maxItems, maxBytes)
}

// PutArtifactScopes applies retention once across one owner's current and
// authorized historical scopes. Scope aliases are selected by the caller's
// workspace, never inferred from a handle or from rows in the database.
func (s *Store) PutArtifactScopes(ctx context.Context, scopes []string, artifact OutputArtifact, maxItems, maxBytes int) error {
	filter, args, err := artifactScopeFilter(scopes)
	if err != nil {
		return err
	}
	if !slices.Contains(scopes, artifact.Scope) {
		return errors.New("output scope is not authorized")
	}
	if maxItems < 1 || maxBytes < 1 || artifact.Bytes < 0 {
		return errors.New("invalid output retention limits")
	}
	if artifact.Bytes > maxBytes {
		return errors.New("output exceeds the artifact retention byte limit")
	}
	tx := s.tx
	if tx == nil {
		tx, err = s.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
	}
	// Reserve the WAL writer on a trigger-free table. Preparing a write on
	// output_artifacts can read FTS metadata before the writer lock is held,
	// leaving a stale read snapshot that SQLite cannot upgrade.
	if _, err := tx.ExecContext(ctx, `UPDATE meta SET value=value WHERE 0`); err != nil {
		return err
	}
	writer := Store{db: s.db, tx: tx}
	if err := writer.EnsureArtifacts(ctx); err != nil {
		return err
	}
	var existingScope string
	err = tx.QueryRowContext(ctx, `SELECT scope FROM output_artifacts WHERE id=?`, artifact.ID).Scan(&existingScope)
	if err != nil && err != sql.ErrNoRows {
		return err
	}
	if err == nil && existingScope != artifact.Scope {
		return errors.New("output handle conflicts with another scope")
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM output_artifacts WHERE scope IN (`+filter+`) AND expires_at<=?`, append(args, artifact.CreatedAt)...); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO output_artifacts(id,scope,title,body,bytes,lines,redactions,generation,created_at,expires_at) VALUES(?,?,?,?,?,?,?,?,?,?)`, artifact.ID, artifact.Scope, artifact.Title, artifact.Body, artifact.Bytes, artifact.Lines, artifact.Redactions, artifact.Generation, artifact.CreatedAt, artifact.ExpiresAt); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM output_artifacts WHERE id IN (SELECT id FROM (SELECT id,ROW_NUMBER() OVER (ORDER BY created_at DESC,id) AS position,SUM(bytes) OVER (ORDER BY created_at DESC,id) AS retained_bytes FROM output_artifacts WHERE scope IN (`+filter+`)) WHERE position>? OR retained_bytes>?)`, append(args, maxItems, maxBytes)...); err != nil {
		return err
	}
	if s.tx == nil {
		return tx.Commit()
	}
	return nil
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
	return s.SearchArtifactScopes(ctx, []string{scope}, question, now, limit)
}

// SearchArtifactScopes filters the entire owner selection before ranking and
// limiting, including old handles without copying or rekeying their rows.
func (s *Store) SearchArtifactScopes(ctx context.Context, scopes []string, question string, now int64, limit int) ([]OutputArtifact, error) {
	filter, args, err := artifactScopeFilter(scopes)
	if err != nil {
		return nil, err
	}
	if limit < 1 || limit > 50 {
		return nil, errors.New("output search limit must be 1 to 50")
	}
	if err := s.EnsureArtifacts(ctx); err != nil {
		return nil, err
	}
	match := literalFTS(question)
	if match == "" {
		return []OutputArtifact{}, nil
	}
	args = append(args, match, now, limit)
	rows, err := s.sql().QueryContext(ctx, `SELECT a.id,a.scope,a.title,snippet(output_artifacts_fts,1,'','', ' ... ',32),a.bytes,a.lines,a.redactions,a.generation,a.created_at,a.expires_at FROM output_artifacts_fts JOIN output_artifacts a ON a.rowid=output_artifacts_fts.rowid WHERE a.scope IN (`+filter+`) AND output_artifacts_fts MATCH ? AND a.expires_at>? ORDER BY bm25(output_artifacts_fts),a.created_at DESC,a.id LIMIT ?`, args...)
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
	return s.PruneArtifactScopes(ctx, []string{scope}, now, all)
}

// PruneArtifactScopes deletes only the selected owner's scopes in one statement
// and retains the secure-delete and active-WAL-reader guarantees.
func (s *Store) PruneArtifactScopes(ctx context.Context, scopes []string, now int64, all bool) (int64, error) {
	filter, args, err := artifactScopeFilter(scopes)
	if err != nil {
		return 0, err
	}
	if err := s.EnsureArtifacts(ctx); err != nil {
		return 0, err
	}
	if _, err := s.sql().ExecContext(ctx, `PRAGMA secure_delete=ON; INSERT INTO output_artifacts_fts(output_artifacts_fts,rank) VALUES('secure-delete',1)`); err != nil {
		return 0, err
	}
	result, err := s.sql().ExecContext(ctx, `DELETE FROM output_artifacts WHERE scope IN (`+filter+`) AND (? OR expires_at<=?)`, append(args, all, now)...)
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

func artifactScopeFilter(scopes []string) (string, []any, error) {
	if len(scopes) == 0 {
		return "", nil, errors.New("output artifacts require an explicit scope")
	}
	args := make([]any, len(scopes), len(scopes)+3)
	for i, scope := range scopes {
		if scope == "" {
			return "", nil, errors.New("output artifacts require a nonempty scope")
		}
		args[i] = scope
	}
	return strings.Repeat("?,", len(scopes)-1) + "?", args, nil
}
