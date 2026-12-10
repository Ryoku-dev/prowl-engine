package brain

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/neur0map/prowl/internal/knowledge"
	"github.com/neur0map/prowl/internal/knowledge/okfv01"
)

type legacyOriginal struct{ Root, Path, Hash, DB, ID, RootIdentity, DBIdentity string }
type removal struct {
	Ref                      Ref
	Note                     NoteLocator
	Topic, Expected, Written string
	Legacy                   []legacyOriginal
	Done, Removed, Preserved bool
}
type purgeOperation struct {
	Result    ForgetResult
	Files     []removal
	Permanent bool
}

func randomToken() (string, error) {
	b := make([]byte, 24)
	if _, e := rand.Read(b); e != nil {
		return "", e
	}
	return hex.EncodeToString(b), nil
}
func (c *Catalog) Forget(ctx context.Context, req ForgetRequest) (ForgetResult, error) {
	return c.forget(ctx, req, true)
}
func (c *Catalog) forget(ctx context.Context, req ForgetRequest, permanent bool) (ForgetResult, error) {
	result := ForgetResult{Purge: PurgePending}
	broad := req.All || req.Topic != "" || req.Secrets
	if !broad && (len(req.Refs) == 0 || len(req.Refs) > 2048) {
		return result, ErrInvalid
	}
	if broad {
		refs, e := c.forgetSelection(ctx, req)
		if e != nil {
			return result, e
		}
		req.Refs = refs
		if len(refs) == 0 {
			result.Purge = PurgeComplete
			return result, nil
		}
	}
	bindings, e := c.selected(ctx, req.Access.Current, req.Access.Selection)
	if e != nil {
		return result, e
	}
	authorized := map[Owner]bool{}
	for _, b := range bindings {
		authorized[b.Owner] = true
	}
	for _, r := range req.Refs {
		if !authorized[r.Owner] {
			return result, ErrNotFound
		}
	}
	// Discover closure first, acquire every owner in canonical order, then recheck
	// it transactionally. Lineage crosses owners only through explicit recipes.
	impacted, e := c.affected(ctx, req.Refs)
	if e != nil {
		return result, e
	}
	owners := make([]Owner, 0, len(impacted))
	for _, m := range impacted {
		owners = append(owners, m.Ref.Owner)
	}
	unlock, e := c.gate(ctx, owners...)
	if e != nil {
		return result, e
	}
	defer unlock()
	policyUnlock, e := c.policyGate(ctx)
	if e != nil {
		return result, e
	}
	defer policyUnlock()
	tx, e := c.db.BeginTx(ctx, nil)
	if e != nil {
		return result, e
	}
	defer tx.Rollback()
	impacted, e = c.affectedFrom(ctx, tx, req.Refs)
	if e != nil {
		return result, e
	}
	for _, r := range req.Refs {
		m, _, e := c.load(ctx, tx, r)
		if e != nil {
			return result, e
		}
		if m.Kind != knowledge.NotebookAutomatic {
			return result, ErrInvalid
		}
		if !req.AllSessions && m.Scope == ScopeSession && (r.Owner != req.Access.Current || m.SessionID == "" || m.SessionID != req.Access.SessionID) {
			return result, ErrNotFound
		}
		if _, e = c.registry.LookupTx(ctx, tx, r.Owner); e != nil {
			return result, e
		}
	}
	id, e := randomToken()
	if e != nil {
		return result, e
	}
	result.OperationID = id
	op := purgeOperation{Result: result, Permanent: permanent}
	var keys []string
	for _, m := range impacted {
		var topic string
		if e = tx.QueryRowContext(ctx, `SELECT topic FROM brain_memory_records WHERE ref=?`, m.Ref.String()).Scan(&topic); errors.Is(e, sql.ErrNoRows) {
			continue
		} else if e != nil {
			return result, e
		}
		var generation uint64
		barrierKey := c.refBarrier(m.Ref)
		if e = tx.QueryRowContext(ctx, `SELECT generation FROM brain_memory_barriers WHERE key=?`, barrierKey).Scan(&generation); e != nil && !errors.Is(e, sql.ErrNoRows) {
			return result, e
		}
		generation++
		for _, k := range []string{barrierKey, topic} {
			if _, e = tx.ExecContext(ctx, `INSERT INTO brain_memory_barriers(key,generation,admission,permanent) VALUES(?,?,'',?) ON CONFLICT(key) DO UPDATE SET generation=excluded.generation,admission='',permanent=max(permanent,excluded.permanent)`, k, generation, boolInt(permanent)); e != nil {
				return result, e
			}
		}
		op.Result.Blocked = append(op.Result.Blocked, Barrier{m.Ref, generation})
		file := removal{Ref: m.Ref, Note: m.Note, Topic: topic}
		var intent []byte
		if e = tx.QueryRowContext(ctx, `SELECT data FROM brain_memory_notes_pending WHERE ref=?`, m.Ref.String()).Scan(&intent); e == nil {
			var p publication
			if e = json.Unmarshal(intent, &p); e != nil {
				return result, e
			}
			file.Expected = hash(p.Document)
			file.Written = p.WrittenHash
		} else if !errors.Is(e, sql.ErrNoRows) {
			return result, e
		}
		rows, e := tx.QueryContext(ctx, `SELECT root,path,hash,db,id,root_identity,db_identity FROM brain_memory_legacy WHERE ref=?`, m.Ref.String())
		if e != nil {
			return result, e
		}
		for rows.Next() {
			var x legacyOriginal
			if e = rows.Scan(&x.Root, &x.Path, &x.Hash, &x.DB, &x.ID, &x.RootIdentity, &x.DBIdentity); e != nil {
				rows.Close()
				return result, e
			}
			file.Legacy = append(file.Legacy, x)
		}
		e = rows.Err()
		rows.Close()
		if e != nil {
			return result, e
		}
		op.Files = append(op.Files, file)
		rows, e = tx.QueryContext(ctx, `SELECT key FROM brain_memory_events WHERE topic=? UNION SELECT event FROM brain_memory_event_outputs WHERE ref=?`, topic, m.Ref.String())
		if e != nil {
			return result, e
		}
		for rows.Next() {
			var key string
			if e = rows.Scan(&key); e != nil {
				rows.Close()
				return result, e
			}
			keys = append(keys, key)
		}
		e = rows.Err()
		rows.Close()
		if e != nil {
			return result, e
		}
		for _, query := range []string{`DELETE FROM brain_memory_vectors WHERE ref=?`, `DELETE FROM brain_memory_fts WHERE ref=?`, `DELETE FROM brain_memory_search WHERE ref=?`, `DELETE FROM brain_memory_concepts WHERE ref=?`, `DELETE FROM brain_memory_notes_pending WHERE ref=?`, `DELETE FROM brain_memory_legacy WHERE ref=?`, `DELETE FROM brain_memory_records WHERE ref=?`, `DELETE FROM brain_memory_event_outputs WHERE ref=?`} {
			if _, e = tx.ExecContext(ctx, query, m.Ref.String()); e != nil {
				return result, e
			}
		}
		if _, e = tx.ExecContext(ctx, `DELETE FROM brain_memory_lineage WHERE parent=? OR child=?`, m.Ref.String(), m.Ref.String()); e != nil {
			return result, e
		}
	}
	for _, key := range keys {
		if _, e = tx.ExecContext(ctx, `DELETE FROM brain_memory_events WHERE key=?`, key); e != nil {
			return result, e
		}
		if _, e = tx.ExecContext(ctx, `UPDATE brain_memory_event_keys SET state='blocked',refs='[]',result=NULL WHERE key=?`, key); e != nil {
			return result, e
		}
		if _, e = tx.ExecContext(ctx, `DELETE FROM brain_memory_event_outputs WHERE event=?`, key); e != nil {
			return result, e
		}
	}
	raw, e := marshal(op)
	if e != nil {
		return result, e
	}
	if _, e = tx.ExecContext(ctx, `INSERT INTO brain_memory_operations VALUES(?,?,'pending')`, id, raw); e != nil {
		return result, e
	}
	if e = tx.Commit(); e != nil {
		return result, e
	}
	return c.purgeLocked(ctx, op)
}
func (c *Catalog) affected(ctx context.Context, refs []Ref) ([]Memory, error) {
	tx, e := c.db.BeginTx(ctx, nil)
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	return c.affectedFrom(ctx, tx, refs)
}
func (c *Catalog) RetryPurge(ctx context.Context, id string) (ForgetResult, error) {
	if !identifier(id) {
		return ForgetResult{}, ErrInvalid
	}
	var raw []byte
	if e := c.db.QueryRowContext(ctx, `SELECT data FROM brain_memory_operations WHERE id=?`, id).Scan(&raw); e != nil {
		return ForgetResult{}, e
	}
	var op purgeOperation
	if e := json.Unmarshal(raw, &op); e != nil {
		return ForgetResult{}, e
	}
	owners := make([]Owner, 0, len(op.Files))
	for _, f := range op.Files {
		owners = append(owners, f.Ref.Owner)
	}
	unlock, e := c.gate(ctx, owners...)
	if e != nil {
		return op.Result, e
	}
	defer unlock()
	return c.purgeLocked(ctx, op)
}
func (c *Catalog) purgeLocked(ctx context.Context, op purgeOperation) (ForgetResult, error) {
	complete := true
	op.Result.Deleted = nil
	op.Result.Preserved = nil
	for i := range op.Files {
		f := &op.Files[i]
		if e := ctx.Err(); e != nil {
			complete = false
			break
		}
		f.Preserved = false
		if !f.Done {
			b, e := c.binding(ctx, f.Ref.Owner)
			if e != nil {
				f.Preserved = true
				complete = false
				continue
			}
			n, e := knowledge.OpenNotebook(ctx, b.MemoryRoot, okfv01.Codec{}, false)
			if e != nil {
				f.Preserved = true
				complete = false
			} else {
				recovered, recoveryErr := c.privacyNotebook(ctx, b, n)
				if recoveryErr != nil {
					n.Close()
					f.Preserved = true
					complete = false
				} else {
					if recovered != n {
						n.Close()
						n = recovered
					}
					b.MemoryRoot = n.Root()
					_, raw, readErr := readCanonical(ctx, b, f.Note.Path)
					if errors.Is(readErr, os.ErrNotExist) {
						f.Done = true
					} else if readErr != nil || hash(raw) != f.Note.Hash && hash(raw) != f.Expected && hash(raw) != f.Written {
						f.Preserved = true
						complete = false
					} else if e = n.DeleteAutomatic(ctx, []string{f.Note.Path}); e != nil {
						f.Preserved = true
						complete = false
					} else {
						f.Done = true
					}
					n.Close()
				}
			}
		}
		for _, legacy := range f.Legacy {
			if e := c.removeLegacy(ctx, legacy); e != nil {
				f.Preserved = true
				complete = false
			}
		}
		if f.Done && !f.Preserved {
			op.Result.Deleted = append(op.Result.Deleted, f.Ref)
		} else {
			op.Result.Preserved = append(op.Result.Preserved, f.Ref)
			complete = false
		}
	}
	op.Result.Purge = PurgePending
	if complete {
		busy, _, _, e := c.checkpoint(ctx)
		if e == nil && busy == 0 {
			op.Result.Purge = PurgeComplete
		}
	}
	data, e := marshal(op)
	if e != nil {
		return op.Result, e
	}
	state := "pending"
	if op.Result.Purge == PurgeComplete {
		state = "complete"
	}
	persistCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 100*time.Millisecond)
	defer cancel()
	if _, e = c.db.ExecContext(persistCtx, `UPDATE brain_memory_operations SET data=?,state=? WHERE id=?`, data, state, op.Result.OperationID); e != nil {
		return op.Result, e
	}
	// Persisting the non-content operation itself creates a tiny new WAL. Truncate
	// again and report readers honestly; no deleted content is written back.
	if op.Result.Purge == PurgeComplete {
		busy, _, _, e := c.checkpoint(ctx)
		if e != nil || busy != 0 {
			op.Result.Purge = PurgePending
		}
	}
	if e = ctx.Err(); e != nil {
		return op.Result, e
	}
	return op.Result, nil
}
func (c *Catalog) checkpoint(ctx context.Context) (int, int, int, error) {
	var busy, log, done int
	e := c.db.QueryRowContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &log, &done)
	return busy, log, done, e
}
func (c *Catalog) Reenable(ctx context.Context, req ReenableRequest) (ReenableResult, error) {
	result := ReenableResult{Ref: req.Ref}
	if req.Owner != req.Ref.Owner || req.ExpectedGeneration == 0 || req.Instruction.Key.Owner != req.Owner {
		return result, ErrInvalid
	}
	unlock, e := c.gate(ctx, req.Owner)
	if e != nil {
		return result, e
	}
	b, e := c.binding(ctx, req.Owner)
	if e != nil {
		unlock()
		return result, e
	}
	if !allowed(b) {
		unlock()
		return result, ErrPolicy
	}
	// Prepare before modifying the barrier, never accept a secret new instruction.
	instruction, prepared, e := c.reenableInstruction(ctx, req, b)
	if e != nil {
		unlock()
		return result, e
	}
	scope := ScopeProject
	session := ""
	if instruction.Event.Kind == "handoff" {
		scope = ScopeSession
		session = instruction.SessionID
	}
	topic := c.topic(req.Owner, scope, session, prepared.TopicKey)
	token, e := randomToken()
	if e != nil {
		unlock()
		return result, e
	}
	tx, e := c.db.BeginTx(ctx, nil)
	if e != nil {
		unlock()
		return result, e
	}
	var generation uint64
	e = tx.QueryRowContext(ctx, `SELECT generation FROM brain_memory_barriers WHERE key=?`, c.refBarrier(req.Ref)).Scan(&generation)
	if e != nil || generation != req.ExpectedGeneration {
		tx.Rollback()
		unlock()
		return result, ErrConflict
	}
	var topicGeneration uint64
	e = tx.QueryRowContext(ctx, `SELECT generation FROM brain_memory_barriers WHERE key=?`, topic).Scan(&topicGeneration)
	if e != nil || topicGeneration != generation {
		tx.Rollback()
		unlock()
		return result, ErrConflict
	}
	var oldKey int
	if !identifier(instruction.Key.ProducerID) || !identifier(instruction.Key.ID) {
		tx.Rollback()
		unlock()
		return result, ErrInvalid
	}
	if e = tx.QueryRowContext(ctx, `SELECT count(*) FROM brain_memory_event_keys WHERE key=?`, c.eventKey(instruction.Key)).Scan(&oldKey); e != nil {
		tx.Rollback()
		unlock()
		return result, e
	}
	if oldKey != 0 {
		tx.Rollback()
		unlock()
		return result, ErrConflict
	}
	for _, k := range []string{c.refBarrier(req.Ref), topic} {
		if _, e = tx.ExecContext(ctx, `UPDATE brain_memory_barriers SET generation=generation+1,admission=? WHERE key=? AND generation=?`, c.digest("admission", token), k, generation); e != nil {
			tx.Rollback()
			unlock()
			return result, e
		}
	}
	e = tx.Commit()
	unlock()
	if e != nil {
		return result, e
	}
	result.Admission = token
	instruction.Admission = token
	receipt, e := c.observe(ctx, instruction, true)
	if e != nil {
		return result, e
	}
	if receipt.State == "blocked" {
		return result, ErrBlocked
	}
	if receipt.State == "ignored" {
		return result, ErrPolicy
	}
	return result, nil
}

// A legacy original is removed only after a no-follow exact-byte validation.
func (c *Catalog) removeLegacy(ctx context.Context, x legacyOriginal) error {
	if !filepath.IsAbs(x.Root) || x.Path != "learned/"+x.ID+".md" || x.RootIdentity == "" {
		return ErrInvalid
	}
	root, _, e := pinLegacyRoot(ctx, x.Root, x.RootIdentity)
	if e != nil {
		return e
	}
	defer root.Close()
	return purgeLegacyDB(ctx, x.DB, x.DBIdentity, x.ID, x.Path, func() error {
		pinned, _, e := pinLegacyRoot(ctx, x.Root, x.RootIdentity)
		if e != nil {
			return e
		}
		pinned.Close()
		raw, e := readLegacyFile(ctx, root, x.Path)
		if errors.Is(e, os.ErrNotExist) {
			return nil
		}
		if e != nil {
			return e
		}
		if hash(raw) != x.Hash {
			return knowledge.ErrNotebookConflict
		}
		return root.Remove(x.Path)
	})
}
