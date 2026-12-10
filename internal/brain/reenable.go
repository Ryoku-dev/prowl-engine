package brain

import (
	"context"
	"errors"

	"github.com/neur0map/prowl/internal/knowledge"
	"github.com/neur0map/prowl/internal/learning"
)

func (c *Catalog) reenableInstruction(ctx context.Context, req ReenableRequest, b Binding) (Observation, learning.PreparedEvent, error) {
	instruction := req.Instruction
	fail := func(e error) (Observation, learning.PreparedEvent, error) {
		return Observation{}, learning.PreparedEvent{}, e
	}
	cfg, e := c.config(ctx, req.Owner)
	if e != nil {
		return fail(e)
	}
	if !cfg.Enabled {
		return fail(ErrPolicy)
	}
	if !b.Available {
		return fail(ErrNotFound)
	}
	if !learning.ValidRecordID(req.Ref.ID) || !identifier(instruction.Key.ProducerID) || !identifier(instruction.Key.ID) || instruction.Key.Epoch != "" && !identifier(instruction.Key.Epoch) || instruction.Admission != "" {
		return fail(ErrInvalid)
	}
	if instruction.Target != nil && *instruction.Target != req.Ref {
		return fail(ErrInvalid)
	}
	if instruction.Origin.Owner != (Owner{}) && instruction.Origin.Owner != req.Owner || instruction.Origin.Root != "" && instruction.Origin.Root != b.SourceRoot {
		return fail(ErrInvalid)
	}
	if instruction.SessionID == "" {
		instruction.SessionID = instruction.Event.Session
	}
	if instruction.Event.Session != "" && instruction.Event.Session != instruction.SessionID {
		return fail(ErrInvalid)
	}
	if instruction.Event.Kind == "handoff" && instruction.SessionID == "" {
		return fail(ErrInvalid)
	}
	instruction.Event.Session = instruction.SessionID
	instruction.Origin.Owner = req.Owner
	instruction.Origin.Root = b.SourceRoot
	instruction.Event.Origin = "user"
	instruction.Event.Project = b.SourceRoot
	instruction.Event.Target = ""
	instruction.Target = nil
	instruction.Event.ProducerID = instruction.Key.ProducerID
	instruction.Event.Epoch = instruction.Key.Epoch
	instruction.Event.EventID = instruction.Key.ID
	var previous, superseded *learning.Record
	tx, e := c.db.BeginTx(ctx, nil)
	if e != nil {
		return fail(e)
	}
	m, _, e := c.load(ctx, tx, req.Ref)
	if e == nil {
		if m.Kind != knowledge.NotebookAutomatic || m.Scope == ScopeSession && (m.SessionID == "" || m.SessionID != instruction.SessionID) {
			tx.Rollback()
			return fail(ErrNotFound)
		}
		previous = m.Record
	} else if !errors.Is(e, ErrNotFound) {
		tx.Rollback()
		return fail(e)
	}
	if instruction.Supersedes != nil {
		r := instruction.Supersedes
		if r.Owner != req.Owner || !learning.ValidRecordID(r.ID) || *r == req.Ref {
			tx.Rollback()
			return fail(ErrInvalid)
		}
		old, _, e := c.load(ctx, tx, *r)
		if e != nil {
			tx.Rollback()
			return fail(e)
		}
		if old.Kind != knowledge.NotebookAutomatic || old.Scope == ScopeReusable || old.Scope == ScopeSession && (old.SessionID == "" || old.SessionID != instruction.SessionID) {
			tx.Rollback()
			return fail(ErrNotFound)
		}
		superseded = old.Record
		instruction.Event.Supersedes = r.ID
	} else if instruction.Event.Supersedes != "" {
		tx.Rollback()
		return fail(ErrInvalid)
	}
	if previous == nil {
		var records int
		if e = tx.QueryRowContext(ctx, `SELECT count(*) FROM brain_memory_records WHERE project=? AND worktree=? AND kind='automatic' AND (expires=0 OR expires>?)`, req.Owner.ProjectID, req.Owner.WorktreeID, c.now().UnixNano()).Scan(&records); e != nil {
			tx.Rollback()
			return fail(e)
		}
		if records >= cfg.MaxRecords {
			tx.Rollback()
			return fail(ErrCapacity)
		}
	}
	tx.Rollback()
	prepared, result, e := learning.Prepare(ctx, instruction.Event, learning.PrepareOptions{SourceRoot: b.SourceRoot, Now: c.now()})
	if e != nil {
		return fail(e)
	}
	if result.Action != "prepared" {
		return fail(ErrInvalid)
	}
	folded, e := learning.Fold(ctx, learning.FoldInput{Prepared: prepared, ID: req.Ref.ID, Scope: learning.StableScope(req.Owner.ProjectID, req.Owner.WorktreeID), AllowRevival: true, Previous: previous, Superseded: superseded, Config: cfg, Now: c.now()})
	if e != nil {
		return fail(e)
	}
	if len(folded.Records) == 0 {
		return fail(ErrInvalid)
	}
	return instruction, prepared, nil
}
