package brain

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/neur0map/prowl/internal/boundedio"
	"github.com/neur0map/prowl/internal/knowledge"
	"github.com/neur0map/prowl/internal/knowledge/okfv01"
	"github.com/neur0map/prowl/internal/learning"
	"github.com/neur0map/prowl/internal/workspace"
)

func readLegacyFile(ctx context.Context, root *os.Root, path string) ([]byte, error) {
	f, e := boundedio.OpenRegularNoFollow(root, path)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	return boundedio.ReadAllContext(ctx, f, knowledge.MaxDocumentBytes)
}
func (c *Catalog) legacyBinding(ctx context.Context, o Owner) (*workspace.Workspace, error) {
	if _, ok := c.registry.(workspaceRegistry); !ok {
		return nil, nil
	}
	tx, e := c.db.BeginTx(ctx, nil)
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	w, _, e := workspace.LookupTxContext(ctx, tx, o.ProjectID, o.WorktreeID)
	return w, e
}
func (c *Catalog) ImportLegacy(ctx context.Context, req LegacyImportRequest) (LegacyImportResult, error) {
	var result LegacyImportResult
	budget, e := bounded(req.Budget, false)
	if e != nil {
		return result, e
	}
	b, e := c.binding(ctx, req.Owner)
	if e != nil {
		return result, e
	}
	if !allowed(b) {
		return result, ErrPolicy
	}
	cfg, e := c.config(ctx, req.Owner)
	if e != nil {
		return result, e
	}
	if !cfg.Enabled {
		return result, nil
	}
	if len(b.LegacyScopes) == 0 {
		return result, nil
	}
	if !filepath.IsAbs(req.KnowledgeRoot) {
		return result, ErrInvalid
	}
	w, e := c.legacyBinding(ctx, req.Owner)
	if e != nil {
		return result, e
	}
	if w != nil && (filepath.Clean(req.KnowledgeRoot) != filepath.Clean(w.Knowledge) || req.DatabasePath != "" && filepath.Clean(req.DatabasePath) != filepath.Clean(w.LegacyDB)) {
		return result, ErrInvalid
	}
	unlock, e := c.gate(ctx, b.Owner)
	if e != nil {
		return result, e
	}
	defer unlock()
	completeKey := c.digest("legacy-complete", ownerKey(b.Owner), req.KnowledgeRoot)
	var complete int
	if e = c.db.QueryRowContext(ctx, `SELECT count(*) FROM brain_memory_imports WHERE key=?`, completeKey).Scan(&complete); e != nil {
		return result, e
	}
	if complete > 0 {
		return result, nil
	}
	root, rootIdentity, e := pinLegacyRoot(ctx, req.KnowledgeRoot, "")
	if errors.Is(e, os.ErrNotExist) {
		return result, nil
	}
	if e != nil {
		return result, e
	}
	defer root.Close()
	directory, e := boundedio.OpenDirectory(root, "learned")
	if errors.Is(e, os.ErrNotExist) {
		return result, nil
	}
	if e != nil {
		return result, e
	}
	names, e := directory.Readdirnames(20001)
	directory.Close()
	if e != nil && !errors.Is(e, io.EOF) {
		return result, e
	}
	if len(names) > 20000 {
		return result, ErrCapacity
	}
	sort.Strings(names)
	dbs := []string{req.DatabasePath}
	if w != nil {
		dbs = append(dbs, w.DB)
	}
	receipts, e := legacyDBReceipts(dbs...)
	if e != nil {
		return result, e
	}
	cursorKey := c.digest("legacy-cursor", ownerKey(b.Owner), req.KnowledgeRoot)
	cursor := ""
	e = c.db.QueryRowContext(ctx, `SELECT value FROM brain_memory_meta WHERE key=?`, cursorKey).Scan(&cursor)
	if e != nil && !errors.Is(e, sql.ErrNoRows) {
		return result, e
	}
	start := time.Now()
	used, seen := 0, 0
	last := cursor
	for _, name := range names {
		if name <= cursor {
			continue
		}
		if e = ctx.Err(); e != nil {
			return result, e
		}
		if seen >= budget.MaxNotes || used >= budget.MaxBytes || time.Since(start) >= budget.MaxDuration {
			result.More = true
			break
		}
		seen++
		last = name
		if !strings.HasSuffix(name, ".md") || !learning.ValidRecordID(strings.TrimSuffix(name, ".md")) {
			result.Skipped++
			continue
		}
		path := "learned/" + name
		raw, e := readLegacyFile(ctx, root, path)
		if e != nil {
			result.Conflicts++
			continue
		}
		used += len(raw)
		if used > budget.MaxBytes {
			last = cursor
			result.More = true
			break
		}
		if e = validateBytes(raw); e != nil {
			result.Conflicts++
			continue
		}
		doc, e := (okfv01.Codec{}).Parse(path, raw)
		if e != nil {
			result.Conflicts++
			continue
		}
		record, ok := learning.DecodeAutomaticDocument(doc, b.LegacyScopes)
		if !ok {
			result.Conflicts++
			continue
		}
		scope := ScopeProject
		session := ""
		if record.Kind == "handoff" {
			scope = ScopeSession
			session = record.Session
			if session == "" {
				result.Conflicts++
				continue
			}
		}
		topic := c.topic(b.Owner, scope, session, record.Topic)
		ref := Ref{b.Owner, record.ID}
		importKey := c.digest("legacy", ref.String(), req.KnowledgeRoot, path)
		tx, e := c.db.BeginTx(ctx, nil)
		if e != nil {
			return result, e
		}
		var imported int
		e = tx.QueryRowContext(ctx, `SELECT count(*) FROM brain_memory_imports WHERE key=?`, importKey).Scan(&imported)
		if e != nil {
			tx.Rollback()
			return result, e
		}
		if imported > 0 {
			tx.Rollback()
			result.Skipped++
			continue
		}
		current, e := c.registry.LookupTx(ctx, tx, b.Owner)
		if e != nil {
			tx.Rollback()
			return result, e
		}
		if !allowed(current) {
			tx.Rollback()
			return result, ErrPolicy
		}
		if e = c.checkBarrier(ctx, tx, topic, ""); e != nil {
			tx.Rollback()
			if errors.Is(e, ErrBlocked) {
				result.Skipped++
				continue
			}
			return result, e
		}
		if e = c.checkBarrier(ctx, tx, c.refBarrier(ref), ""); e != nil {
			tx.Rollback()
			if errors.Is(e, ErrBlocked) {
				result.Skipped++
				continue
			}
			return result, e
		}
		var existing int
		if e = tx.QueryRowContext(ctx, `SELECT count(*) FROM brain_memory_records WHERE ref=? OR (project=? AND worktree=? AND topic=?)`, ref.String(), b.Owner.ProjectID, b.Owner.WorktreeID, topic).Scan(&existing); e != nil {
			tx.Rollback()
			return result, e
		}
		if existing > 0 {
			tx.Rollback()
			result.Conflicts++
			continue
		}
		// The original remains byte-for-byte untouched; publish a separately owned
		// notebook copy preserving the old ID, counts, status, sessions and expiry.
		record.Scope = learning.StableScope(b.Owner.ProjectID, b.Owner.WorktreeID)
		copyDoc, e := learning.RecordDocument(record)
		if e != nil {
			tx.Rollback()
			result.Conflicts++
			continue
		}
		origin := Origin{Owner: b.Owner, Root: b.SourceRoot}
		m := Memory{Ref: ref, Scope: scope, SessionID: session, Kind: knowledge.NotebookAutomatic, Origin: origin, Record: &record, Note: NoteLocator{Owner: b.Owner, Path: path}}
		for _, a := range record.Evidence {
			m.Evidence = append(m.Evidence, Evidence{origin, a})
		}
		if e = c.stage(ctx, tx, m, topic, "", current.PolicyVersion, copyDoc); e != nil {
			tx.Rollback()
			return result, e
		}
		if _, e = tx.ExecContext(ctx, `INSERT INTO brain_memory_imports VALUES(?)`, importKey); e != nil {
			tx.Rollback()
			return result, e
		}
		for _, db := range receipts {
			if _, e = tx.ExecContext(ctx, `INSERT OR IGNORE INTO brain_memory_legacy VALUES(?,?,?,?,?,?,?,?)`, ref.String(), req.KnowledgeRoot, path, hash(raw), db.Path, record.ID, rootIdentity, db.Identity); e != nil {
				tx.Rollback()
				return result, e
			}
		}
		if e = tx.Commit(); e != nil {
			return result, e
		}
		var data []byte
		if e = c.db.QueryRowContext(ctx, `SELECT data FROM brain_memory_notes_pending WHERE ref=?`, ref.String()).Scan(&data); e != nil {
			return result, e
		}
		var p publication
		if e = json.Unmarshal(data, &p); e != nil {
			return result, e
		}
		if e = c.publish(ctx, b, p); e != nil {
			return result, e
		}
		result.Imported++
	}
	result.read = seen
	result.bytes = used
	if !result.More {
		last = ""
		if _, e = c.db.ExecContext(ctx, `INSERT OR IGNORE INTO brain_memory_imports VALUES(?)`, completeKey); e != nil {
			return result, e
		}
	}
	_, e = c.db.ExecContext(ctx, `INSERT INTO brain_memory_meta VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, cursorKey, last)
	return result, e
}

func purgeLegacyDB(ctx context.Context, path, identity, id, note string, remove func() error) error {
	if path == "" {
		return remove()
	}
	if !filepath.IsAbs(path) {
		return ErrInvalid
	}
	release, check, e := pinLegacyDB(ctx, path, identity)
	if e != nil {
		return e
	}
	defer release()
	db, e := sql.Open("sqlite3", dsn(path, "rw"))
	if e != nil {
		return e
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	var exists int
	if e = db.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE name='meta' AND type='table'`).Scan(&exists); e != nil {
		return e
	}
	if e = check(); e != nil {
		return e
	}
	if exists > 0 {
		var version int
		if e = db.QueryRowContext(ctx, `SELECT value FROM meta WHERE key='schema_version'`).Scan(&version); e != nil {
			return e
		}
		if version > 8 || version < 1 {
			return ErrConflict
		}
	}
	if _, e = db.ExecContext(ctx, `PRAGMA secure_delete=ON`); e != nil {
		return e
	}
	tx, e := db.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	if e = tx.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE name='knowledge_search_fts'`).Scan(&exists); e != nil {
		return e
	}
	if exists > 0 {
		if _, e = tx.ExecContext(ctx, `INSERT INTO knowledge_search_fts(knowledge_search_fts,rank) VALUES('secure-delete',1)`); e != nil {
			return e
		}
	}
	// External-content FTS is deleted by its validated table trigger; standalone
	// legacy FTS needs an explicit delete, authorized by the original ID/path row.
	if exists > 0 {
		var ddl string
		if e = tx.QueryRowContext(ctx, `SELECT sql FROM sqlite_master WHERE name='knowledge_search_fts'`).Scan(&ddl); e != nil {
			return e
		}
		if !strings.Contains(strings.ToLower(ddl), "content=") {
			if _, e = tx.ExecContext(ctx, `DELETE FROM knowledge_search_fts WHERE id=? AND EXISTS(SELECT 1 FROM knowledge_search WHERE id=? AND path=?)`, id, id, note); e != nil {
				return e
			}
		}
	}
	for _, table := range []string{"knowledge_search", "knowledge_documents"} {
		if e = tx.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE name=? AND type='table'`, table).Scan(&exists); e != nil {
			return e
		}
		if exists == 0 {
			continue
		}
		query := `DELETE FROM knowledge_search WHERE id=? AND path=?`
		if table == "knowledge_documents" {
			query = `DELETE FROM knowledge_documents WHERE concept_id=? AND path=?`
		}
		if _, e = tx.ExecContext(ctx, query, id, note); e != nil {
			return e
		}
	}
	if e = check(); e != nil {
		return e
	}
	if e = remove(); e != nil {
		return e
	}
	if e = check(); e != nil {
		return e
	}
	if e = tx.Commit(); e != nil {
		return e
	}
	var busy, log, done int
	if e = db.QueryRowContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &log, &done); e != nil {
		return e
	}
	if busy != 0 {
		return ErrConflict
	}
	return check()
}
