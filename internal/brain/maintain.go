package brain

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/neur0map/prowl/internal/knowledge"
	"github.com/neur0map/prowl/internal/learning"
)

func (c *Catalog) runOwner(ctx context.Context, b Binding, budget Budget) (MaintenanceResult, error) {
	var result MaintenanceResult
	start := time.Now()
	used := 0
	for result.Events < budget.MaxEvents && result.Notes < budget.MaxNotes && used < budget.MaxBytes && time.Since(start) < budget.MaxDuration {
		if e := ctx.Err(); e != nil {
			return result, e
		}
		var raw []byte
		e := c.db.QueryRowContext(ctx, `SELECT data FROM brain_memory_notes_pending WHERE project=? AND worktree=? ORDER BY rowid LIMIT 1`, b.Owner.ProjectID, b.Owner.WorktreeID).Scan(&raw)
		if e == nil {
			if used+len(raw) > budget.MaxBytes {
				result.More = true
				break
			}
			var p publication
			if e = json.Unmarshal(raw, &p); e != nil {
				return result, e
			}
			used += len(raw)
			if e = c.publish(ctx, b, p); e != nil {
				if errors.Is(e, knowledge.ErrNotebookConflict) {
					if e = c.discardConflictingIntent(ctx, p); e != nil {
						return result, e
					}
					result.Notes++
					continue
				}
				result.More = true
				return result, e
			}
			result.Notes++
			continue
		}
		if !errors.Is(e, sql.ErrNoRows) {
			return result, e
		}
		if !b.Available {
			result.More = true
			break
		}
		var key string
		e = c.db.QueryRowContext(ctx, `SELECT key,payload FROM brain_memory_events WHERE project=? AND worktree=? AND state='accepted' ORDER BY seq LIMIT 1`, b.Owner.ProjectID, b.Owner.WorktreeID).Scan(&key, &raw)
		if errors.Is(e, sql.ErrNoRows) {
			break
		}
		if e != nil {
			return result, e
		}
		if used+len(raw) > budget.MaxBytes {
			result.More = true
			break
		}
		var j journalEvent
		if e = json.Unmarshal(raw, &j); e != nil {
			return result, e
		}
		used += len(raw)
		if e = c.foldOne(ctx, b, key, j); e != nil {
			result.More = true
			return result, e
		}
		result.Events++
	}
	var pending int
	e := c.db.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM brain_memory_notes_pending WHERE project=? AND worktree=?)+(SELECT count(*) FROM brain_memory_events WHERE project=? AND worktree=? AND state='accepted')`, b.Owner.ProjectID, b.Owner.WorktreeID, b.Owner.ProjectID, b.Owner.WorktreeID).Scan(&pending)
	if e != nil {
		return result, e
	}
	result.More = result.More || pending > 0
	result.bytes = used
	return result, nil
}
func (c *Catalog) selected(ctx context.Context, current Owner, s Selection) ([]Binding, error) {
	s, e := normalizeSelection(s, current)
	if e != nil {
		return nil, e
	}
	tx, e := c.db.BeginTx(ctx, nil)
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	return c.registry.SelectTx(ctx, tx, current, s)
}
func (c *Catalog) Maintain(ctx context.Context, req MaintenanceRequest) (MaintenanceResult, error) {
	var result MaintenanceResult
	budget, e := bounded(req.Budget, false)
	if e != nil {
		return result, e
	}
	bindings, e := c.selected(ctx, req.Current, req.Selection)
	if e != nil {
		return result, e
	}
	start := time.Now()
	used := 0
	cursor := ""
	e = c.db.QueryRowContext(ctx, `SELECT value FROM brain_memory_meta WHERE key='maintenance_cursor'`).Scan(&cursor)
	if e != nil && !errors.Is(e, sql.ErrNoRows) {
		return result, e
	}
	sort.Slice(bindings, func(i, j int) bool { return ownerKey(bindings[i].Owner) < ownerKey(bindings[j].Owner) })
	at := sort.Search(len(bindings), func(i int) bool { return ownerKey(bindings[i].Owner) > cursor })
	bindings = append(bindings[at:], bindings[:at]...)
	last := cursor
	for _, b := range bindings {
		if e = ctx.Err(); e != nil {
			return result, e
		}
		if time.Since(start) >= budget.MaxDuration || result.Events >= budget.MaxEvents || result.Notes >= budget.MaxNotes || used >= budget.MaxBytes {
			result.More = true
			break
		}
		last = ownerKey(b.Owner)
		if !allowed(b) {
			continue
		}
		if w, e := c.legacyBinding(ctx, b.Owner); e != nil {
			return result, e
		} else if w != nil && w.LegacyPath != "" {
			imported, e := c.ImportLegacy(ctx, LegacyImportRequest{Owner: b.Owner, KnowledgeRoot: w.Knowledge, DatabasePath: w.LegacyDB, Budget: Budget{MaxNotes: budget.MaxNotes - result.Notes, MaxEvents: budget.MaxEvents - result.Events, MaxBytes: budget.MaxBytes - used, MaxDuration: budget.MaxDuration - time.Since(start)}})
			if e != nil {
				return result, e
			}
			result.Notes += imported.read
			used += imported.bytes
			if imported.More {
				result.More = true
				continue
			}
		}
		if result.Notes >= budget.MaxNotes || used >= budget.MaxBytes || time.Since(start) >= budget.MaxDuration {
			result.More = true
			continue
		}
		unlock, e := c.gate(ctx, b.Owner)
		if e != nil {
			return result, e
		}
		remaining := budget
		remaining.MaxEvents -= result.Events
		remaining.MaxNotes -= result.Notes
		remaining.MaxBytes -= used
		remaining.MaxDuration -= time.Since(start)
		r, e := c.runOwner(ctx, b, remaining)
		unlock()
		result.Events += r.Events
		result.Notes += r.Notes
		used += r.bytes
		result.More = result.More || r.More
		if e != nil {
			return result, e
		}
		if result.Notes >= budget.MaxNotes || used >= budget.MaxBytes || time.Since(start) >= budget.MaxDuration {
			result.More = true
			continue
		}
		if b.Available {
			// Expiry is privacy cleanup, but not a permanent topic ban. Replay receipts
			// survive while genuinely new evidence may start a new retention generation.
			rows, e := c.db.QueryContext(ctx, `SELECT data FROM brain_memory_records WHERE project=? AND worktree=? AND kind='automatic' AND expires>0 AND expires<=? LIMIT ?`, b.Owner.ProjectID, b.Owner.WorktreeID, c.now().UnixNano(), budget.MaxNotes-result.Notes)
			if e != nil {
				return result, e
			}
			var expired []Memory
			for rows.Next() {
				var data []byte
				if e = rows.Scan(&data); e != nil {
					rows.Close()
					return result, e
				}
				if used+len(data) > budget.MaxBytes {
					result.More = true
					break
				}
				used += len(data)
				var m Memory
				if e = json.Unmarshal(data, &m); e != nil {
					rows.Close()
					return result, e
				}
				expired = append(expired, m)
			}
			e = rows.Err()
			rows.Close()
			if e != nil {
				return result, e
			}
			for _, m := range expired {
				if time.Since(start) >= budget.MaxDuration {
					result.More = true
					break
				}
				if _, e = c.forget(ctx, ForgetRequest{Access: Access{Current: b.Owner, SessionID: m.SessionID}, Refs: []Ref{m.Ref}}, false); e != nil {
					return result, e
				}
				result.Notes++
			}
			if !r.More && result.Notes < budget.MaxNotes && used < budget.MaxBytes && time.Since(start) < budget.MaxDuration {
				n, e := c.consolidate(ctx, b, budget.MaxNotes-result.Notes)
				if e != nil {
					return result, e
				}
				result.Notes += n
			}
			if result.Notes < budget.MaxNotes && used < budget.MaxBytes && time.Since(start) < budget.MaxDuration {
				if e = c.overview(ctx, b); e != nil && !errors.Is(e, knowledge.ErrNotebookConflict) {
					return result, e
				}
				result.Notes++
			}
		}
		if result.Notes >= budget.MaxNotes || used >= budget.MaxBytes || time.Since(start) >= budget.MaxDuration {
			result.More = true
			continue
		}
		remaining = budget
		remaining.MaxEvents -= result.Events
		if remaining.MaxEvents < 1 {
			remaining.MaxEvents = 1
		}
		remaining.MaxNotes -= result.Notes
		remaining.MaxBytes -= used
		remaining.MaxDuration -= time.Since(start)
		refreshedBytes := 0
		refreshed, e := c.refresh(ctx, RefreshRequest{Access: Access{Current: req.Current, SessionID: SessionID(ctx), Selection: Selection{Mode: SelectProjects, ProjectIDs: []string{b.Owner.ProjectID}, WorktreeIDs: []string{b.Owner.WorktreeID}}}, Budget: remaining}, &refreshedBytes)
		result.Notes += refreshed.Read
		used += refreshedBytes
		result.More = result.More || refreshed.More
		if e != nil {
			return result, e
		}
	}
	tx, e := c.db.BeginTx(ctx, nil)
	if e != nil {
		return result, e
	}
	defer tx.Rollback()
	result.PrunedEvents, e = c.pruneForTx(ctx, tx, 0, 0, budget.MaxEvents-result.Events)
	if e != nil {
		return result, e
	}
	if _, e = tx.ExecContext(ctx, `INSERT INTO brain_memory_meta(key,value) VALUES('maintenance_cursor',?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, last); e != nil {
		return result, e
	}
	e = tx.Commit()
	return result, e
}
func (c *Catalog) consolidate(ctx context.Context, b Binding, limit int) (int, error) {
	if !b.Policy.ShareReusable || !allowed(b) || !b.Available || limit <= 0 {
		return 0, nil
	}
	unlock, e := c.gate(ctx, b.Owner)
	if e != nil {
		return 0, e
	}
	defer unlock()
	rows, e := c.db.QueryContext(ctx, `SELECT data FROM brain_memory_records WHERE project=? AND worktree=? AND scope='project' AND kind='automatic' AND state='active' AND status='verified' AND freshness='current' AND json_extract(data,'$.Record.observations')>=2 AND json_extract(data,'$.Record.helpful')>=1 ORDER BY ref LIMIT ?`, b.Owner.ProjectID, b.Owner.WorktreeID, limit)
	if e != nil {
		return 0, e
	}
	var candidates []Memory
	for rows.Next() {
		var data []byte
		if e = rows.Scan(&data); e != nil {
			rows.Close()
			return 0, e
		}
		var m Memory
		if e = json.Unmarshal(data, &m); e != nil {
			rows.Close()
			return 0, e
		}
		candidates = append(candidates, m)
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return 0, e
	}
	count := 0
	for _, parent := range candidates {
		if parent.Record == nil || len(parent.Evidence) == 0 {
			continue
		}
		sources, e := c.recipeSources(ctx, parent)
		if e != nil {
			return count, e
		}
		if len(sources) == 0 {
			continue
		}
		identity := parent.Ref.String()
		var epoch uint64
		e = c.db.QueryRowContext(ctx, `SELECT generation FROM brain_memory_barriers WHERE key=?`, c.refBarrier(parent.Ref)).Scan(&epoch)
		if e != nil && !errors.Is(e, sql.ErrNoRows) {
			return count, e
		}
		identity += fmt.Sprint("/", epoch)
		ref := Ref{b.Owner, "auto_" + c.digest("reusable", identity)[:32]}
		topic := c.digest("reusable-topic", identity)
		var parents []Ref
		var evidence []Evidence
		var fingerprint strings.Builder
		for _, source := range sources {
			parents = append(parents, source.Ref)
			evidence = append(evidence, source.Evidence...)
			fmt.Fprintf(&fingerprint, "%s/%d/%s;", source.Ref.String(), source.Version, source.Note.Hash)
		}
		generation := c.digest("recipe-generation", fingerprint.String())
		tx, e := c.db.BeginTx(ctx, nil)
		if e != nil {
			return count, e
		}
		m, _, loadErr := c.load(ctx, tx, ref)
		if loadErr != nil && !errors.Is(loadErr, ErrNotFound) {
			tx.Rollback()
			return count, loadErr
		}
		if loadErr == nil && m.Record != nil && m.Record.LastEvent == generation {
			tx.Rollback()
			continue
		}
		current, e := c.registry.LookupTx(ctx, tx, b.Owner)
		if e != nil {
			tx.Rollback()
			return count, e
		}
		if !allowed(current) || !current.Policy.ShareReusable {
			tx.Rollback()
			continue
		}
		if e = c.checkBarrier(ctx, tx, topic, ""); e != nil {
			tx.Rollback()
			if errors.Is(e, ErrBlocked) {
				continue
			}
			return count, e
		}
		valid := true
		for _, source := range sources {
			var version uint64
			var state string
			if e = tx.QueryRowContext(ctx, `SELECT version,state FROM brain_memory_records WHERE ref=?`, source.Ref.String()).Scan(&version, &state); e != nil || version != source.Version || state != "active" {
				valid = false
				break
			}
			origin, e := c.registry.LookupTx(ctx, tx, source.Ref.Owner)
			if e != nil || !allowed(origin) || !origin.Policy.ShareReusable {
				valid = false
				break
			}
		}
		if !valid {
			tx.Rollback()
			continue
		}
		copy := *parent.Record
		copy.ID = ref.ID
		copy.Path = "learned/" + ref.ID + ".md"
		copy.LastEvent = generation
		copy.Summary = "Reusable observational recipe: " + copy.Topic
		copy.Content += "\n\nReusable observation derived from repeated current source evidence and helpful feedback. Every source origin remains independent; this is not accepted policy and does not establish causality."
		doc, e := learning.RecordDocument(copy)
		if e != nil {
			tx.Rollback()
			return count, e
		}
		for _, source := range sources {
			doc.Prowl.Related = append(doc.Prowl.Related, source.Ref.String())
		}
		if errors.Is(loadErr, ErrNotFound) {
			m = Memory{Ref: ref, Scope: ScopeReusable, Kind: knowledge.NotebookAutomatic, Origin: parent.Origin, Note: NoteLocator{Owner: b.Owner, Path: copy.Path}}
		}
		m.Record = &copy
		m.Parents = parents
		m.Evidence = evidence
		if e = c.stage(ctx, tx, m, topic, "", current.PolicyVersion, doc); e != nil {
			tx.Rollback()
			return count, e
		}
		if e = tx.Commit(); e != nil {
			return count, e
		}
		var raw []byte
		if e = c.db.QueryRowContext(ctx, `SELECT data FROM brain_memory_notes_pending WHERE ref=?`, ref.String()).Scan(&raw); e != nil {
			return count, e
		}
		var p publication
		if e = json.Unmarshal(raw, &p); e != nil {
			return count, e
		}
		if e = c.publish(ctx, b, p); e != nil {
			return count, e
		}
		count++
	}
	return count, nil
}
func (c *Catalog) overview(ctx context.Context, b Binding) error {
	rows, e := c.db.QueryContext(ctx, `SELECT data FROM brain_memory_records WHERE project=? AND worktree=? AND state='active' AND scope<>'session' ORDER BY ref LIMIT 256`, b.Owner.ProjectID, b.Owner.WorktreeID)
	if e != nil {
		return e
	}
	var body strings.Builder
	fmt.Fprintf(&body, "# Project memory overview\n\nSource: `%s`\n\nThese are observations and durable notes, not accepted policy. Links use opaque IDs so this editable index never duplicates private observation text.\n\n", b.SourceRoot)
	for rows.Next() {
		var raw []byte
		if e = rows.Scan(&raw); e != nil {
			rows.Close()
			return e
		}
		var m Memory
		if e = json.Unmarshal(raw, &m); e != nil {
			rows.Close()
			return e
		}
		if m.Ref.ID == "project-overview" {
			continue
		}
		title := m.Ref.ID
		trust, fresh := "durable", "canonical"
		if m.Record != nil {
			title = m.Record.Kind + " observation (" + m.Ref.ID + ")"
			trust = m.Record.Trust
			fresh = m.Record.Freshness
		}
		title = strings.NewReplacer("[", "(", "]", ")", "\n", " ", "|", "/").Replace(title)
		fmt.Fprintf(&body, "- [%s](%s) · %s · %s · provenance `%s`\n", title, m.Note.Path, trust, fresh, ownerKey(m.Origin.Owner))
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return e
	}
	_, e = c.PutNote(ctx, PutNoteRequest{Owner: b.Owner, Note: knowledge.NotebookNote{Path: "project-overview.md", Kind: knowledge.NotebookDurable, Document: &knowledge.Document{Type: "Reference", Title: "Project memory overview: " + b.Owner.ProjectID, Description: "Source-backed project observations and durable notebook links", Body: []byte(body.String()), Prowl: knowledge.Metadata{ID: "project-overview", Source: "durable", Status: "observed"}}}})
	return e
}
