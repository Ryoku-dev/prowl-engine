package brain

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"

	"github.com/neur0map/prowl/internal/learning"
)

type eventProof struct {
	Key          EventKey
	Digest, Hash string
	Data         []byte
	Valid        bool
}

// Resource bounds only; semantic validation remains exclusively in Prepare.
func replayBytes(o Observation) bool {
	if len(o.Event.Evidence) > 8 {
		return false
	}
	e := o.Event
	total := 0
	for _, s := range []string{o.Key.Owner.ProjectID, o.Key.Owner.WorktreeID, o.Key.ProducerID, o.Key.Epoch, o.Key.ID, o.SessionID, o.Origin.Root, o.Origin.Revision, o.Admission, e.Kind, e.Session, e.Project, e.Agent, e.Origin, e.Topic, e.Query, e.Command, e.Summary, e.Outcome, e.Cause, e.Fix, e.Target, e.Rating, e.Supersedes, e.Timestamp, e.ProducerID, e.Epoch, e.EventID} {
		total += len(s)
		if total > learning.MaxEventBytes {
			return false
		}
	}
	for _, a := range e.Evidence {
		total += len(a.Path) + len(a.Symbol) + len(a.ContentHash)
		if total > learning.MaxEventBytes {
			return false
		}
	}
	return true
}
func (c *Catalog) proof(o Observation) (eventProof, error) {
	var p eventProof
	if !replayBytes(o) {
		return p, nil
	}
	raw, e := marshal(o)
	if e != nil {
		return p, e
	}
	if len(raw) > learning.MaxEventBytes {
		return p, nil
	}
	p = eventProof{Key: o.Key, Data: raw, Digest: c.digest("payload", string(raw)), Valid: true}
	if p.Key.ProducerID == "" && p.Key.Epoch == "" && p.Key.ID == "" {
		p.Key.ProducerID = "compat-v1"
		p.Key.Epoch = "original"
		p.Key.ID = c.digest("compat", p.Digest)
	}
	p.Hash = c.eventKey(p.Key)
	return p, nil
}
func (c *Catalog) replay(ctx context.Context, p eventProof) (Receipt, bool, error) {
	if !p.Valid {
		return Receipt{}, false, nil
	}
	tx, e := c.db.BeginTx(ctx, nil)
	if e != nil {
		return Receipt{}, false, e
	}
	defer tx.Rollback()
	b, e := c.registry.LookupTx(ctx, tx, p.Key.Owner)
	if e != nil {
		return Receipt{}, false, e
	}
	if !allowed(b) {
		return Receipt{}, false, ErrPolicy
	}
	var digest, state string
	var data, result []byte
	e = tx.QueryRowContext(ctx, `SELECT digest,state,refs,result FROM brain_memory_event_keys WHERE key=?`, p.Hash).Scan(&digest, &state, &data, &result)
	if errors.Is(e, sql.ErrNoRows) {
		return Receipt{}, false, nil
	}
	if e != nil {
		return Receipt{}, false, e
	}
	if digest != p.Digest {
		return Receipt{}, true, ErrConflict
	}
	r, e := decodeReceipt(Receipt{Key: p.Key}, state, data, result)
	if state != "blocked" {
		r.State = "duplicate"
	}
	return r, true, e
}
func (c *Catalog) resumeReplay(ctx context.Context, r Receipt) (Receipt, error) {
	if !r.More {
		return r, nil
	}
	b, e := c.binding(ctx, r.Key.Owner)
	if e != nil {
		return r, e
	}
	if !b.Available {
		return r, nil
	}
	if w, e := c.legacyBinding(ctx, b.Owner); e != nil {
		return r, e
	} else if w != nil && w.LegacyPath != "" {
		imported, e := c.ImportLegacy(ctx, LegacyImportRequest{Owner: b.Owner, KnowledgeRoot: w.Knowledge, DatabasePath: w.LegacyDB, Budget: c.foreground})
		if e != nil {
			return r, e
		}
		if imported.More {
			return r, nil
		}
	}
	unlock, e := c.gate(ctx, b.Owner)
	if e != nil {
		return r, e
	}
	defer unlock()
	b, e = c.binding(ctx, b.Owner)
	if e != nil {
		return r, e
	}
	work, e := c.runOwner(ctx, b, c.foreground)
	if e != nil {
		return r, e
	}
	r.More = work.More
	r, e = c.receipt(ctx, c.eventKey(r.Key), r)
	if r.State != "blocked" {
		r.State = "duplicate"
	}
	return r, e
}
func knownSourceRoot(b Binding, root string) bool {
	if filepath.Clean(root) == filepath.Clean(b.SourceRoot) {
		return true
	}
	for _, scope := range b.LegacyScopes {
		if learning.Scope(root) == scope {
			return true
		}
	}
	return false
}

// Historical aliases are provenance, not alternate global selectors. Absolute
// historical anchors are made relative before Prepare reads the current owner.
func bindEvidence(b Binding, original Observation, event learning.Event) learning.Event {
	copied := false
	for i, a := range event.Evidence {
		if !filepath.IsAbs(a.Path) {
			continue
		}
		for _, root := range []string{original.Origin.Root, original.Event.Project} {
			if root == "" || !knownSourceRoot(b, root) {
				continue
			}
			relative, e := filepath.Rel(root, a.Path)
			if e != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
				continue
			}
			if !copied {
				event.Evidence = append([]learning.Evidence(nil), event.Evidence...)
				copied = true
			}
			event.Evidence[i].Path = filepath.ToSlash(relative)
			break
		}
	}
	return event
}
