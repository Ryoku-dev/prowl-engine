package brain

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/neur0map/prowl/internal/knowledge"
	"github.com/neur0map/prowl/internal/knowledge/okfv01"
	"github.com/neur0map/prowl/internal/learning"
	"github.com/neur0map/prowl/internal/workspace"
)

func (c *Catalog) PutNote(ctx context.Context, req PutNoteRequest) (Ref, error) {
	if !validOwner(req.Owner) || req.Note.Kind != knowledge.NotebookDurable || req.Note.Document == nil || !identifier(req.Note.Document.Prowl.ID) {
		return Ref{}, ErrInvalid
	}
	document := *req.Note.Document
	document.Path = req.Note.Path
	req.Note.Document = &document
	ref := Ref{req.Owner, req.Note.Document.Prowl.ID}
	raw, e := (okfv01.Codec{}).Marshal(req.Note.Document)
	if e != nil {
		return Ref{}, e
	}
	if e = validateBytes(raw); e != nil {
		return Ref{}, e
	}
	unlock, e := c.gate(ctx, req.Owner)
	if e != nil {
		return Ref{}, e
	}
	defer unlock()
	b, e := c.binding(ctx, req.Owner)
	if e != nil {
		return Ref{}, e
	}
	if !allowed(b) {
		return Ref{}, ErrPolicy
	}
	// Durable human annotations/frontmatter are checked as well as new generated
	// input, before Upsert preserves them into a new canonical generation.
	if _, _, e = readCanonical(ctx, b, req.Note.Path); e != nil && !errors.Is(e, os.ErrNotExist) && !errors.Is(e, knowledge.ErrNotebookCollision) {
		return Ref{}, e
	}
	tx, e := c.db.BeginTx(ctx, nil)
	if e != nil {
		return Ref{}, e
	}
	defer tx.Rollback()
	current, e := c.registry.LookupTx(ctx, tx, req.Owner)
	if e != nil {
		return Ref{}, e
	}
	if !allowed(current) {
		return Ref{}, ErrPolicy
	}
	m, _, e := c.load(ctx, tx, ref)
	if errors.Is(e, ErrNotFound) {
		m = Memory{Ref: ref, Scope: ScopeProject, Kind: knowledge.NotebookDurable, Origin: Origin{Owner: req.Owner, Root: b.SourceRoot}, Note: NoteLocator{Owner: req.Owner, Path: req.Note.Path}}
	} else if e != nil {
		return Ref{}, e
	} else if m.Kind != knowledge.NotebookDurable || m.Note.Path != req.Note.Path {
		return Ref{}, ErrConflict
	}
	if e = c.stage(ctx, tx, m, c.digest("durable", ref.String()), "", current.PolicyVersion, req.Note.Document); e != nil {
		return Ref{}, e
	}
	if e = tx.Commit(); e != nil {
		return Ref{}, e
	}
	var data []byte
	if e = c.db.QueryRowContext(ctx, `SELECT data FROM brain_memory_notes_pending WHERE ref=?`, ref.String()).Scan(&data); e != nil {
		return Ref{}, e
	}
	var p publication
	if e = json.Unmarshal(data, &p); e != nil {
		return Ref{}, e
	}
	if e = c.publish(ctx, b, p); e != nil {
		return Ref{}, e
	}
	return ref, nil
}
func (c *Catalog) Refresh(ctx context.Context, req RefreshRequest) (RefreshResult, error) {
	return c.refresh(ctx, req, nil)
}
func (c *Catalog) refresh(ctx context.Context, req RefreshRequest, consumed *int) (RefreshResult, error) {
	var result RefreshResult
	budget, e := bounded(req.Budget, false)
	if e != nil {
		return result, e
	}
	bindings, e := c.selected(ctx, req.Access.Current, req.Access.Selection)
	if e != nil {
		return result, e
	}
	start := time.Now()
	used := 0
	defer func() {
		if consumed != nil {
			*consumed = used
		}
	}()
	for _, b := range bindings {
		if !allowed(b) {
			continue
		}
		cursorKey := c.digest("refresh-cursor", ownerKey(b.Owner))
		var cursor string
		e = c.db.QueryRowContext(ctx, `SELECT value FROM brain_memory_meta WHERE key=?`, cursorKey).Scan(&cursor)
		if e != nil && !errors.Is(e, sql.ErrNoRows) {
			return result, e
		}
		rows, e := c.db.QueryContext(ctx, `SELECT ref,data FROM brain_memory_records WHERE project=? AND worktree=? AND state<>'pending' AND ref>? ORDER BY ref LIMIT ?`, b.Owner.ProjectID, b.Owner.WorktreeID, cursor, budget.MaxNotes-result.Read+1)
		if e != nil {
			return result, e
		}
		type item struct {
			ref  string
			data []byte
		}
		var items []item
		for rows.Next() {
			var x item
			if e = rows.Scan(&x.ref, &x.data); e != nil {
				rows.Close()
				return result, e
			}
			items = append(items, x)
		}
		e = rows.Err()
		rows.Close()
		if e != nil {
			return result, e
		}
		finished := true
		for _, x := range items {
			if e = ctx.Err(); e != nil {
				return result, e
			}
			if result.Read >= budget.MaxNotes || used+len(x.data) > budget.MaxBytes || time.Since(start) >= budget.MaxDuration {
				result.More = true
				finished = false
				break
			}
			var m Memory
			if e = json.Unmarshal(x.data, &m); e != nil {
				return result, e
			}
			size, sizeErr := canonicalSize(b, m.Note.Path)
			if sizeErr == nil && int64(used+len(x.data))+size > int64(budget.MaxBytes) {
				result.More = true
				finished = false
				break
			}
			cursor = x.ref
			used += len(x.data) + int(size)
			result.Read++
			// Never let named/all-project refresh read another session's private handoff.
			if m.Scope == ScopeSession && (m.Ref.Owner != req.Access.Current || m.SessionID == "" || m.SessionID != req.Access.SessionID) {
				continue
			}
			if m.Scope == ScopeReusable && !b.Policy.ShareReusable {
				continue
			}
			unlock, e := c.gate(ctx, b.Owner)
			if e != nil {
				return result, e
			}
			doc, raw, readErr := readCanonical(ctx, b, m.Note.Path)
			if readErr != nil || m.Kind == knowledge.NotebookAutomatic && hash(raw) != m.Note.Hash {
				unlock()
				if errors.Is(readErr, os.ErrNotExist) {
					result.Missing++
					if m.Kind == knowledge.NotebookAutomatic {
						_, e = c.forget(ctx, ForgetRequest{Access: Access{Current: b.Owner, SessionID: m.SessionID}, Refs: []Ref{m.Ref}}, true)
						if e != nil {
							return result, e
						}
					} else {
						if e = c.hide(ctx, m.Ref); e != nil {
							return result, e
						}
					}
				} else {
					result.Conflicts++
					if e = c.hide(ctx, m.Ref); e != nil {
						return result, e
					}
				}
				continue
			}
			changed := hash(raw) != m.Note.Hash
			if changed {
				m.Note.Hash = hash(raw)
				m.Note.Generation++
				m.Version++
				result.Changed++
			}
			if m.Record != nil {
				m.Record.Freshness = learning.RecordFreshness(*m.Record, b.SourceRoot, c.now(), nil)
				if len(m.Evidence) > 0 {
					m.Record.Freshness = c.evidenceFreshness(ctx, m)
				}
				if !b.Available {
					m.Record.Freshness = "unavailable"
				}
				if m.Record.Freshness != "current" && m.Record.Trust == "source-verified" {
					m.Record.Trust = "observed"
				}
			}
			tx, e := c.db.BeginTx(ctx, nil)
			if e != nil {
				unlock()
				return result, e
			}
			current, e := c.registry.LookupTx(ctx, tx, b.Owner)
			if e != nil {
				tx.Rollback()
				unlock()
				return result, e
			}
			if !allowed(current) || current.PolicyVersion != b.PolicyVersion {
				tx.Rollback()
				unlock()
				continue
			}
			var topic string
			var version uint64
			e = tx.QueryRowContext(ctx, `SELECT topic,version FROM brain_memory_records WHERE ref=?`, m.Ref.String()).Scan(&topic, &version)
			if e != nil {
				tx.Rollback()
				unlock()
				if errors.Is(e, sql.ErrNoRows) {
					continue
				}
				return result, e
			}
			if e = c.checkBarrier(ctx, tx, c.refBarrier(m.Ref), ""); e != nil {
				tx.Rollback()
				unlock()
				continue
			}
			if changed && version+1 != m.Version || !changed && version != m.Version {
				tx.Rollback()
				unlock()
				continue
			}
			data, e := marshal(m)
			if e != nil {
				tx.Rollback()
				unlock()
				return result, e
			}
			fresh := ""
			if m.Record != nil {
				fresh = m.Record.Freshness
			}
			if _, e = tx.ExecContext(ctx, `UPDATE brain_memory_records SET data=?,state='active',freshness=?,version=? WHERE ref=?`, data, fresh, m.Version, m.Ref.String()); e == nil {
				e = c.projectTx(ctx, tx, m, doc, raw)
			}
			if e == nil {
				e = tx.Commit()
			} else {
				tx.Rollback()
			}
			unlock()
			if e != nil {
				return result, e
			}
			if req.Embedder != nil && time.Since(start) < budget.MaxDuration {
				embedded, e := c.embedNote(ctx, b, m, doc, req.Embedder, budget.MaxDuration-time.Since(start))
				if e != nil {
					if errors.Is(e, context.DeadlineExceeded) && ctx.Err() == nil {
						result.More = true
						finished = false
						break
					}
					return result, e
				}
				if embedded {
					result.Embedded++
				}
			}
		}
		if finished {
			cursor = ""
		}
		if _, e = c.db.ExecContext(ctx, `INSERT INTO brain_memory_meta(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, cursorKey, cursor); e != nil {
			return result, e
		}
		if result.More {
			break
		}
	}
	return result, nil
}
func (c *Catalog) hide(ctx context.Context, ref Ref) error {
	tx, e := c.db.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	for _, query := range []string{`UPDATE brain_memory_records SET state='conflict' WHERE ref=?`, `DELETE FROM brain_memory_search WHERE ref=?`, `DELETE FROM brain_memory_fts WHERE ref=?`, `DELETE FROM brain_memory_vectors WHERE ref=?`} {
		if _, e = tx.ExecContext(ctx, query, ref.String()); e != nil {
			return e
		}
	}
	return tx.Commit()
}

// Config uses the same strict learner loader without opening the source index.
func (c *Catalog) config(ctx context.Context, o Owner) (learning.Config, error) {
	path := ""
	if _, ok := c.registry.(workspaceRegistry); ok {
		tx, e := c.db.BeginTx(ctx, nil)
		if e != nil {
			return learning.Config{}, e
		}
		w, _, e := workspace.LookupTxContext(ctx, tx, o.ProjectID, o.WorktreeID)
		tx.Rollback()
		if e != nil {
			return learning.Config{}, e
		}
		path = filepath.Join(w.Path, "learning.toml")
	}
	return learning.LoadConfigContext(ctx, path)
}
