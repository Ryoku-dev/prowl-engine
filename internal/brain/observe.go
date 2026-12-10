package brain

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/neur0map/prowl/internal/knowledge"
	"github.com/neur0map/prowl/internal/knowledge/okfv01"
	"github.com/neur0map/prowl/internal/learning"
)

type journalEvent struct {
	Observation  Observation
	Event        learning.Event
	Topic        string
	Ref          Ref
	Accepted     time.Time
	AllowRevival bool
}
type publication struct {
	Memory                  Memory
	Document                []byte
	BeforeHash, WrittenHash string
	Event                   string
	Policy                  uint64
}

func (c *Catalog) topic(o Owner, scope Scope, session, topic string) string {
	return c.digest("topic", ownerKey(o), string(scope), session, strings.Join(strings.Fields(strings.ToLower(topic)), " "))
}
func (c *Catalog) refBarrier(r Ref) string { return c.digest("record", r.String()) }
func (c *Catalog) eventKey(k EventKey) string {
	return c.digest("event", ownerKey(k.Owner), k.ProducerID, k.Epoch, k.ID)
}
func (c *Catalog) checkBarrier(ctx context.Context, tx *sql.Tx, key, admission string) error {
	var token string
	var permanent int
	e := tx.QueryRowContext(ctx, `SELECT admission,permanent FROM brain_memory_barriers WHERE key=?`, key).Scan(&token, &permanent)
	if errors.Is(e, sql.ErrNoRows) {
		return nil
	}
	if e != nil {
		return e
	}
	if permanent != 0 && (token == "" || admission == "" || !equalToken(token, c.digest("admission", admission))) {
		return ErrBlocked
	}
	return nil
}
func equalToken(a, b string) bool { return a == b }
func (c *Catalog) load(ctx context.Context, tx *sql.Tx, r Ref) (Memory, string, error) {
	var data []byte
	var topic string
	e := tx.QueryRowContext(ctx, `SELECT data,topic FROM brain_memory_records WHERE ref=?`, r.String()).Scan(&data, &topic)
	if errors.Is(e, sql.ErrNoRows) {
		return Memory{}, "", ErrNotFound
	}
	if e != nil {
		return Memory{}, "", e
	}
	var m Memory
	e = json.Unmarshal(data, &m)
	return m, topic, e
}
func (c *Catalog) Observe(ctx context.Context, o Observation) (Receipt, error) {
	return c.observe(ctx, o, false)
}
func (c *Catalog) observe(ctx context.Context, o Observation, revival bool) (Receipt, error) {
	receipt := Receipt{}
	original := o
	if !validOwner(o.Key.Owner) {
		return receipt, ErrInvalid
	}
	if v := strings.ToLower(os.Getenv("PROWL_LEARNING")); v == "off" || v == "false" || v == "0" {
		receipt.State = "ignored"
		receipt.Result = &learning.Result{Action: "disabled", Reason: "automatic learning is disabled"}
		return receipt, nil
	}
	cfg, e := c.config(ctx, o.Key.Owner)
	if e != nil {
		return receipt, e
	}
	if !cfg.Enabled {
		receipt.State = "ignored"
		receipt.Result = &learning.Result{Action: "disabled", Reason: "automatic learning is disabled"}
		return receipt, nil
	}
	b, e := c.binding(ctx, o.Key.Owner)
	if e != nil {
		return receipt, e
	}
	if !allowed(b) {
		return receipt, ErrPolicy
	}
	receipt.Key.Owner = b.Owner
	if o.Origin.Owner != (Owner{}) && o.Origin.Owner != b.Owner {
		return receipt, ErrInvalid
	}
	if o.Origin.Root != "" {
		root, e := filepath.Abs(o.Origin.Root)
		if e != nil || !knownSourceRoot(b, root) {
			return receipt, ErrInvalid
		}
		o.Origin.Root = root
	} else {
		o.Origin.Root = b.SourceRoot
	}
	o.Origin.Owner = b.Owner
	if len(o.Origin.Revision) > 256 || validateBytes([]byte(o.Origin.Revision)) != nil {
		return receipt, ErrInvalid
	}
	if o.SessionID == "" {
		o.SessionID = o.Event.Session
	}
	if o.Event.Session != "" && o.Event.Session != o.SessionID {
		return receipt, ErrInvalid
	}
	o.Event.Session = o.SessionID
	if o.Event.Kind == "handoff" && o.SessionID == "" {
		return receipt, ErrInvalid
	}
	if len(o.SessionID) > 1024 || validateBytes([]byte(o.SessionID)) != nil {
		return receipt, ErrInvalid
	}
	if o.Event.Project != "" && !knownSourceRoot(b, o.Event.Project) {
		return receipt, ErrInvalid
	}
	o.Event.Project = b.SourceRoot
	if o.Target == nil && o.Event.Target != "" || o.Supersedes == nil && o.Event.Supersedes != "" {
		return receipt, ErrInvalid
	}
	for _, r := range []*Ref{o.Target, o.Supersedes} {
		if r != nil && (r.Owner != b.Owner || !learning.ValidRecordID(r.ID)) {
			return receipt, ErrInvalid
		}
	}
	if o.Target != nil {
		o.Event.Target = o.Target.ID
	}
	if o.Supersedes != nil {
		o.Event.Supersedes = o.Supersedes.ID
	}
	if o.Key.ProducerID != "" || o.Key.Epoch != "" || o.Key.ID != "" {
		if !identifier(o.Key.ProducerID) || o.Key.Epoch != "" && !identifier(o.Key.Epoch) || !identifier(o.Key.ID) {
			return receipt, ErrInvalid
		}
		o.Event.ProducerID = o.Key.ProducerID
		o.Event.Epoch = o.Key.Epoch
		o.Event.EventID = o.Key.ID
	}
	// Digest producer bytes before evidence filling; a retry cannot change identity
	// merely because source files changed or acceptance time advanced.
	if e = observationEnvelope(o); e != nil {
		return receipt, e
	}
	proof, e := c.proof(original)
	if e != nil {
		return receipt, e
	}
	if prior, found, e := c.replay(ctx, proof); e != nil {
		return receipt, e
	} else if found {
		return c.resumeReplay(ctx, prior)
	}
	if !b.Available {
		return receipt, ErrNotFound
	}
	o.Event = bindEvidence(b, original, o.Event)
	prepared, result, e := learning.Prepare(ctx, o.Event, learning.PrepareOptions{SourceRoot: b.SourceRoot, Now: c.now()})
	if e != nil {
		return receipt, e
	}
	if result.Action != "prepared" {
		receipt.State = "ignored"
		receipt.Result = &result
		return receipt, nil
	}
	legacyMore := false
	if w, e := c.legacyBinding(ctx, o.Key.Owner); e != nil {
		return receipt, e
	} else if w != nil && w.LegacyPath != "" {
		imported, e := c.ImportLegacy(ctx, LegacyImportRequest{Owner: o.Key.Owner, KnowledgeRoot: w.Knowledge, DatabasePath: w.LegacyDB, Budget: c.foreground})
		if e != nil {
			return receipt, e
		}
		legacyMore = imported.More
	}
	if !proof.Valid {
		return receipt, ErrInvalid
	}
	if e = validateBytes(proof.Data); e != nil {
		receipt.State = "ignored"
		receipt.Result = &learning.Result{Action: "rejected", Reason: "secret-shaped content is not retained"}
		return receipt, nil
	}
	digest := proof.Digest
	o.Key = proof.Key
	receipt.Key = o.Key
	key := proof.Hash
	scope := ScopeProject
	session := ""
	if o.Event.Kind == "handoff" {
		scope = ScopeSession
		session = o.SessionID
	}
	unlock, e := c.gate(ctx, o.Key.Owner)
	if e != nil {
		return receipt, e
	}
	defer unlock()
	tx, e := c.db.BeginTx(ctx, nil)
	if e != nil {
		return receipt, e
	}
	defer tx.Rollback()
	current, e := c.registry.LookupTx(ctx, tx, b.Owner)
	if e != nil {
		return receipt, e
	}
	if !allowed(current) || current.PolicyVersion != b.PolicyVersion {
		return receipt, ErrPolicy
	}
	var priorDigest, state string
	var refsData, resultData []byte
	e = tx.QueryRowContext(ctx, `SELECT digest,state,refs,result FROM brain_memory_event_keys WHERE key=?`, key).Scan(&priorDigest, &state, &refsData, &resultData)
	if e == nil {
		if priorDigest != digest {
			return receipt, ErrConflict
		}
		receipt, e = decodeReceipt(receipt, state, refsData, resultData)
		if state != "blocked" {
			receipt.State = "duplicate"
		}
		return receipt, e
	}
	if !errors.Is(e, sql.ErrNoRows) {
		return receipt, e
	}
	topic := c.topic(b.Owner, scope, session, prepared.TopicKey)
	ref := Ref{b.Owner, "auto_" + topic[:32]}
	var mapped string
	e = tx.QueryRowContext(ctx, `SELECT ref FROM brain_memory_topics WHERE topic=?`, topic).Scan(&mapped)
	if e == nil {
		ref, e = ParseRef(mapped)
		if e != nil {
			return receipt, e
		}
	} else if !errors.Is(e, sql.ErrNoRows) {
		return receipt, e
	}
	var previous *Memory
	if o.Target != nil {
		m, t, e := c.load(ctx, tx, *o.Target)
		if e != nil {
			return receipt, e
		}
		if m.Kind != knowledge.NotebookAutomatic || m.Scope == ScopeReusable || m.Scope == ScopeSession && (m.SessionID == "" || m.SessionID != o.SessionID) {
			return receipt, ErrNotFound
		}
		scope = m.Scope
		session = m.SessionID
		topic = t
		ref = m.Ref
		previous = &m
	} else {
		var data []byte
		e = tx.QueryRowContext(ctx, `SELECT data FROM brain_memory_records WHERE project=? AND worktree=? AND topic=?`, b.Owner.ProjectID, b.Owner.WorktreeID, topic).Scan(&data)
		if e == nil {
			var m Memory
			if e = json.Unmarshal(data, &m); e != nil {
				return receipt, e
			}
			ref = m.Ref
			previous = &m
		} else if !errors.Is(e, sql.ErrNoRows) {
			return receipt, e
		}
	}
	if o.Supersedes != nil {
		m, _, e := c.load(ctx, tx, *o.Supersedes)
		if e != nil {
			return receipt, e
		}
		if m.Kind != knowledge.NotebookAutomatic || m.Scope != scope || m.SessionID != session || m.Ref == ref {
			return receipt, ErrInvalid
		}
	}
	if previous != nil && previous.Scope == ScopeSession && previous.SessionID != o.SessionID {
		return receipt, ErrNotFound
	}
	if previous == nil {
		var records int
		if e = tx.QueryRowContext(ctx, `SELECT count(*) FROM brain_memory_records WHERE project=? AND worktree=? AND kind='automatic' AND (expires=0 OR expires>?)`, b.Owner.ProjectID, b.Owner.WorktreeID, c.now().UnixNano()).Scan(&records); e != nil {
			return receipt, e
		}
		if records >= cfg.MaxRecords {
			return receipt, ErrCapacity
		}
	}
	for _, barrier := range []string{topic, c.refBarrier(ref)} {
		if e = c.checkBarrier(ctx, tx, barrier, o.Admission); e != nil {
			if !errors.Is(e, ErrBlocked) {
				return receipt, e
			}
			_, e = tx.ExecContext(ctx, `INSERT INTO brain_memory_event_keys(key,digest,state,refs,accepted) VALUES(?,?,'blocked','[]',?)`, key, digest, c.now().UnixNano())
			if e != nil {
				return receipt, e
			}
			if e = tx.Commit(); e != nil {
				return receipt, e
			}
			receipt.State = "blocked"
			return receipt, nil
		}
	}
	j := journalEvent{Observation: o, Event: prepared.Event, Topic: topic, Ref: ref, Accepted: c.now().UTC(), AllowRevival: revival}
	j.Observation.Event = learning.Event{}
	payload, e := marshal(j)
	if e != nil {
		return receipt, e
	}
	if int64(len(payload)) > c.retention.MaxEventBytes {
		return receipt, ErrCapacity
	}
	if _, e = c.pruneForTx(ctx, tx, 1, int64(len(payload)), c.foreground.MaxEvents); e != nil {
		return receipt, e
	}
	var count, bytes int64
	if e = tx.QueryRowContext(ctx, `SELECT count(*),coalesce(sum(length(payload)),0) FROM brain_memory_events`).Scan(&count, &bytes); e != nil {
		return receipt, e
	}
	if count >= int64(c.retention.MaxEventRows) || bytes+int64(len(payload)) > c.retention.MaxEventBytes {
		return receipt, ErrCapacity
	}
	if _, e = tx.ExecContext(ctx, `INSERT INTO brain_memory_event_keys(key,digest,state,refs,accepted) VALUES(?,?,'accepted','[]',?)`, key, digest, j.Accepted.UnixNano()); e != nil {
		return receipt, e
	}
	if _, e = tx.ExecContext(ctx, `INSERT INTO brain_memory_events(key,project,worktree,topic,scope,session,accepted,state,payload) VALUES(?,?,?,?,?,?,?,'accepted',?)`, key, b.Owner.ProjectID, b.Owner.WorktreeID, topic, string(scope), session, j.Accepted.UnixNano(), payload); e != nil {
		return receipt, e
	}
	if e = tx.Commit(); e != nil {
		return receipt, e
	}
	receipt.State = "accepted"
	if legacyMore {
		receipt.More = true
		return receipt, nil
	}
	run, e := c.runOwner(ctx, b, c.foreground)
	if e != nil {
		return receipt, e
	}
	receipt.More = run.More
	return c.receipt(ctx, key, receipt)
}
func (c *Catalog) stage(ctx context.Context, tx *sql.Tx, m Memory, topic, event string, policy uint64, doc *knowledge.Document) error {
	if _, e := tx.ExecContext(ctx, `INSERT OR IGNORE INTO brain_memory_topics VALUES(?,?)`, topic, m.Ref.String()); e != nil {
		return e
	}
	if m.Record != nil {
		if _, e := tx.ExecContext(ctx, `INSERT INTO brain_memory_concepts VALUES(?,?) ON CONFLICT(ref) DO UPDATE SET concept=excluded.concept`, m.Ref.String(), c.concept(m.Record)); e != nil {
			return e
		}
	}
	if event != "" {
		if _, e := tx.ExecContext(ctx, `INSERT OR IGNORE INTO brain_memory_event_outputs VALUES(?,?)`, event, m.Ref.String()); e != nil {
			return e
		}
	}
	data, e := (okfv01.Codec{}).Marshal(doc)
	if e != nil {
		return e
	}
	if e = validateBytes(data); e != nil {
		return e
	}
	before := m.Note.Hash
	m.Version++
	m.Note.Generation++
	m.Document = nil
	intent := publication{Memory: m, Document: data, BeforeHash: before, Event: event, Policy: policy}
	p, e := marshal(intent)
	if e != nil {
		return e
	}
	md, e := marshal(m)
	if e != nil {
		return e
	}
	expires := int64(0)
	status, fresh := "", ""
	if m.Record != nil {
		status = m.Record.Status
		fresh = m.Record.Freshness
		if t, e := time.Parse(time.RFC3339, m.Record.ExpiresAt); e == nil {
			expires = t.UnixNano()
		}
	}
	_, e = tx.ExecContext(ctx, `INSERT INTO brain_memory_records(ref,project,worktree,topic,scope,session,kind,state,expires,status,freshness,data,version) VALUES(?,?,?,?,?,?,?,'pending',?,?,?,?,?) ON CONFLICT(ref) DO UPDATE SET scope=excluded.scope,session=excluded.session,state='pending',expires=excluded.expires,status=excluded.status,freshness=excluded.freshness,data=excluded.data,version=excluded.version`, m.Ref.String(), m.Ref.Owner.ProjectID, m.Ref.Owner.WorktreeID, topic, string(m.Scope), m.SessionID, string(m.Kind), expires, status, fresh, md, m.Version)
	if e != nil {
		return e
	}
	_, e = tx.ExecContext(ctx, `INSERT INTO brain_memory_notes_pending VALUES(?,?,?,?,?,?) ON CONFLICT(ref) DO UPDATE SET event=excluded.event,policy=excluded.policy,data=excluded.data`, m.Ref.String(), m.Ref.Owner.ProjectID, m.Ref.Owner.WorktreeID, event, policy, p)
	if e != nil {
		return e
	}
	for _, parent := range m.Parents {
		if _, e = tx.ExecContext(ctx, `INSERT OR IGNORE INTO brain_memory_lineage VALUES(?,?,?)`, parent.String(), m.Ref.String(), event); e != nil {
			return e
		}
	}
	return nil
}
func (c *Catalog) foldOne(ctx context.Context, b Binding, key string, j journalEvent) error {
	cfg, e := c.config(ctx, b.Owner)
	if e != nil {
		return e
	}
	if !cfg.Enabled {
		return ErrPolicy
	}
	event := j.Event
	event.Project = b.SourceRoot
	prepared, result, e := learning.Prepare(ctx, event, learning.PrepareOptions{SourceRoot: b.SourceRoot, Now: j.Accepted})
	if e != nil {
		return e
	}
	if result.Action != "prepared" {
		return ErrInvalid
	}
	tx, e := c.db.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	current, e := c.registry.LookupTx(ctx, tx, b.Owner)
	if e != nil {
		return e
	}
	if !allowed(current) {
		return ErrPolicy
	}
	for _, k := range []string{j.Topic, c.refBarrier(j.Ref)} {
		if e = c.checkBarrier(ctx, tx, k, j.Observation.Admission); e != nil {
			return e
		}
	}
	var state string
	if e = tx.QueryRowContext(ctx, `SELECT state FROM brain_memory_events WHERE key=?`, key).Scan(&state); e != nil {
		return e
	}
	if state != "accepted" {
		return nil
	}
	m, _, e := c.load(ctx, tx, j.Ref)
	var previous *learning.Record
	if errors.Is(e, ErrNotFound) {
		m = Memory{Ref: j.Ref, Scope: ScopeProject, Kind: knowledge.NotebookAutomatic, Origin: j.Observation.Origin, Note: NoteLocator{Owner: b.Owner, Path: "learned/" + j.Ref.ID + ".md"}}
		if j.Event.Kind == "handoff" {
			m.Scope = ScopeSession
			m.SessionID = j.Observation.SessionID
		}
	} else if e != nil {
		return e
	} else {
		previous = m.Record
	}
	if previous != nil {
		if expiry, e := time.Parse(time.RFC3339, previous.ExpiresAt); e == nil && !expiry.After(j.Accepted) {
			previous = nil
		}
	}
	var superseded *learning.Record
	var old Memory
	var oldTopic string
	if j.Observation.Supersedes != nil {
		old, oldTopic, e = c.load(ctx, tx, *j.Observation.Supersedes)
		if e != nil {
			return e
		}
		superseded = old.Record
	}
	out, e := learning.Fold(ctx, learning.FoldInput{Prepared: prepared, ID: j.Ref.ID, Scope: learning.StableScope(b.Owner.ProjectID, b.Owner.WorktreeID), AllowRevival: j.AllowRevival, Previous: previous, Superseded: superseded, Config: cfg, Now: j.Accepted})
	if e != nil {
		return e
	}
	var refs []Ref
	for _, r := range out.Records {
		target := m
		topic := j.Topic
		if r.ID != m.Ref.ID {
			target = old
			topic = oldTopic
		}
		copy := r
		target.Record = &copy
		target.Evidence = nil
		target.Origin = j.Observation.Origin
		for _, a := range r.Evidence {
			target.Evidence = append(target.Evidence, Evidence{target.Origin, a})
		}
		doc, e := learning.RecordDocument(r)
		if e != nil {
			return e
		}
		if e = c.stage(ctx, tx, target, topic, key, current.PolicyVersion, doc); e != nil {
			return e
		}
		refs = append(refs, target.Ref)
	}
	refsJSON, e := marshal(refs)
	if e != nil {
		return e
	}
	folded := c.qualifyResult(out.Result, b.Owner)
	resultJSON, e := marshal(folded)
	if e != nil {
		return e
	}
	state = "staged"
	if len(out.Records) == 0 {
		state = "applied"
	}
	if _, e = tx.ExecContext(ctx, `UPDATE brain_memory_events SET state=? WHERE key=?`, state, key); e != nil {
		return e
	}
	if _, e = tx.ExecContext(ctx, `UPDATE brain_memory_event_keys SET state=?,refs=?,result=? WHERE key=?`, state, refsJSON, resultJSON, key); e != nil {
		return e
	}
	return tx.Commit()
}
func (c *Catalog) publish(ctx context.Context, b Binding, p publication) error {
	if p.Memory.Kind == knowledge.NotebookAutomatic {
		cfg, e := c.config(ctx, b.Owner)
		if e != nil {
			return e
		}
		if !cfg.Enabled {
			return ErrPolicy
		}
	}
	policyUnlock, e := c.policyGate(ctx)
	if e != nil {
		return e
	}
	defer policyUnlock()
	// Caller holds the cross-process owner gate, never an SQLite transaction.
	tx, e := c.db.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	current, e := c.registry.LookupTx(ctx, tx, b.Owner)
	if e != nil {
		tx.Rollback()
		return e
	}
	_, topic, e := c.load(ctx, tx, p.Memory.Ref)
	if e != nil {
		tx.Rollback()
		return e
	}
	for _, k := range []string{topic, c.refBarrier(p.Memory.Ref)} {
		if e = c.checkBarrier(ctx, tx, k, ""); errors.Is(e, ErrBlocked) { // An explicitly admitted current generation is checked against its durable intent below.
			var token string
			e = tx.QueryRowContext(ctx, `SELECT admission FROM brain_memory_barriers WHERE key=?`, k).Scan(&token)
			if e == nil && token != "" {
				e = nil
			} else {
				e = ErrBlocked
			}
		}
		if e != nil {
			tx.Rollback()
			return e
		}
	}
	for _, parent := range p.Memory.Parents {
		var state string
		if e = tx.QueryRowContext(ctx, `SELECT state FROM brain_memory_records WHERE ref=?`, parent.String()).Scan(&state); e != nil || state != "active" {
			tx.Rollback()
			return ErrBlocked
		}
		origin, e := c.registry.LookupTx(ctx, tx, parent.Owner)
		if e != nil || !allowed(origin) || !origin.Policy.ShareReusable {
			tx.Rollback()
			return ErrPolicy
		}
	}
	if !allowed(current) || current.MemoryRoot != b.MemoryRoot {
		tx.Rollback()
		return ErrPolicy
	}
	p.Policy = current.PolicyVersion
	tx.Rollback()
	doc, e := (okfv01.Codec{}).Parse(p.Memory.Note.Path, p.Document)
	if e != nil {
		return e
	}
	if e = validateBytes(p.Document); e != nil {
		return e
	}
	n, e := knowledge.OpenNotebook(ctx, b.MemoryRoot, okfv01.Codec{}, c.canCreateNotebook(b, p.Memory.Note.Generation))
	if e != nil {
		return e
	}
	defer n.Close()
	// After a crash following Upsert, matching canonical bytes finish this intent
	// without running Fold or incrementing the notebook generation again.
	existing, raw, readErr := readCanonical(ctx, b, p.Memory.Note.Path)
	same := readErr == nil && hash(raw) == hash(p.Document)
	if !same {
		if p.Memory.Kind == knowledge.NotebookAutomatic && readErr == nil && p.BeforeHash != "" && hash(raw) != p.BeforeHash && hash(raw) != p.WrittenHash {
			return knowledge.ErrNotebookConflict
		}
		existing, e = n.Upsert(ctx, knowledge.NotebookNote{Path: p.Memory.Note.Path, Kind: p.Memory.Kind, Document: doc})
		if e != nil {
			return e
		}
	}
	_ = existing
	canonical, raw, e := readCanonical(ctx, b, p.Memory.Note.Path)
	if e != nil {
		return e
	}
	canonical, raw, e = c.repairStale(ctx, b, &p, n, canonical, raw)
	if e != nil {
		return e
	}
	m := p.Memory
	m.Note.Hash = hash(raw)
	m.Document = nil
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
	tx, e = c.db.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	again, e := c.registry.LookupTx(ctx, tx, b.Owner)
	if e != nil {
		return e
	}
	if !allowed(again) || again.PolicyVersion != p.Policy {
		return ErrPolicy
	}
	var version uint64
	var barrierCount int
	if e = tx.QueryRowContext(ctx, `SELECT version FROM brain_memory_records WHERE ref=?`, m.Ref.String()).Scan(&version); e != nil {
		return e
	}
	if version != m.Version {
		return ErrConflict
	}
	if e = tx.QueryRowContext(ctx, `SELECT count(*) FROM brain_memory_notes_pending WHERE ref=?`, m.Ref.String()).Scan(&barrierCount); e != nil {
		return e
	}
	if barrierCount == 0 {
		return ErrBlocked
	}
	data, e := marshal(m)
	if e != nil {
		return e
	}
	status, fresh := "", ""
	if m.Record != nil {
		status = m.Record.Status
		fresh = m.Record.Freshness
	}
	if _, e = tx.ExecContext(ctx, `UPDATE brain_memory_records SET state='active',data=?,status=?,freshness=? WHERE ref=? AND version=?`, data, status, fresh, m.Ref.String(), m.Version); e != nil {
		return e
	}
	if e = c.projectTx(ctx, tx, m, canonical, raw); e != nil {
		return e
	}
	if _, e = tx.ExecContext(ctx, `DELETE FROM brain_memory_notes_pending WHERE ref=?`, m.Ref.String()); e != nil {
		return e
	}
	if e = c.updateReceiptTrust(ctx, tx, p, m); e != nil {
		return e
	}
	if p.Event != "" {
		var pending int
		if e = tx.QueryRowContext(ctx, `SELECT count(*) FROM brain_memory_notes_pending WHERE event=?`, p.Event).Scan(&pending); e != nil {
			return e
		}
		if pending == 0 {
			if _, e = tx.ExecContext(ctx, `UPDATE brain_memory_events SET state='applied' WHERE key=?`, p.Event); e != nil {
				return e
			}
			if _, e = tx.ExecContext(ctx, `UPDATE brain_memory_event_keys SET state='applied' WHERE key=?`, p.Event); e != nil {
				return e
			}
		}
	}
	return tx.Commit()
}
func (c *Catalog) projectTx(ctx context.Context, tx *sql.Tx, m Memory, doc *knowledge.Document, raw []byte) error {
	ref := m.Ref.String()
	h := hash(raw)
	if _, e := tx.ExecContext(ctx, `DELETE FROM brain_memory_vectors WHERE ref=? AND text_hash<>?`, ref, h); e != nil {
		return e
	}
	if _, e := tx.ExecContext(ctx, `DELETE FROM brain_memory_fts WHERE ref=?`, ref); e != nil {
		return e
	}
	if _, e := tx.ExecContext(ctx, `INSERT INTO brain_memory_search VALUES(?,?,?,?) ON CONFLICT(ref) DO UPDATE SET hash=excluded.hash,title=excluded.title,body=excluded.body`, ref, h, doc.Title, string(doc.Body)); e != nil {
		return e
	}
	_, e := tx.ExecContext(ctx, `INSERT INTO brain_memory_fts(ref,title,body) VALUES(?,?,?)`, ref, doc.Title, string(doc.Body))
	return e
}
func (c *Catalog) pruneTx(ctx context.Context, tx *sql.Tx) (int, error) {
	return c.pruneForTx(ctx, tx, 0, 0, c.foreground.MaxEvents)
}
func (c *Catalog) pruneForTx(ctx context.Context, tx *sql.Tx, reserveRows int, reserveBytes int64, limit int) (int, error) {
	res, e := tx.ExecContext(ctx, `DELETE FROM brain_memory_events WHERE seq IN (SELECT seq FROM brain_memory_events WHERE state='applied' AND accepted<? ORDER BY seq LIMIT ?)`, c.now().Add(-c.retention.EventTTL).UnixNano(), limit)
	if e != nil {
		return 0, e
	}
	n, _ := res.RowsAffected()
	for int(n) < limit {
		var count, bytes int64
		if e = tx.QueryRowContext(ctx, `SELECT count(*),coalesce(sum(length(payload)),0) FROM brain_memory_events`).Scan(&count, &bytes); e != nil {
			return int(n), e
		}
		if count+int64(reserveRows) <= int64(c.retention.MaxEventRows) && bytes+reserveBytes <= c.retention.MaxEventBytes {
			break
		}
		res, e = tx.ExecContext(ctx, `DELETE FROM brain_memory_events WHERE seq=(SELECT seq FROM brain_memory_events WHERE state='applied' ORDER BY seq LIMIT 1)`)
		if e != nil {
			return int(n), e
		}
		deleted, _ := res.RowsAffected()
		if deleted == 0 {
			break
		}
		n += deleted
	}
	return int(n), nil
}
