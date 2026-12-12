package research

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"time"

	"github.com/neur0map/prowl/internal/brain"
	"github.com/neur0map/prowl/internal/knowledge"
	"github.com/neur0map/prowl/internal/learning"
)

// Promote records an explicit observed correspondence as a provisional canonical
// brain lesson. The external source remains untrusted; neither a successful test
// nor a matching local anchor proves an external claim or grants policy status.
// Session evidence cannot be widened into brain's project-scoped lesson API.
func (s *Store) Promote(ctx context.Context, req PromoteRequest) (LessonResult, error) {
	var out LessonResult
	if req.Access.SessionID != "" {
		return out, ErrPolicy
	}
	if req.Summary == "" || len(req.Summary) > 1400 || !safeText(req.Summary) || req.Evidence.Observation == "" || len(req.Evidence.Observation) > 1400 || !safeText(req.Evidence.Observation) || len(req.Evidence.Anchors) == 0 || len(req.Evidence.Anchors) > 16 {
		return out, ErrInvalid
	}
	if req.Evidence.Kind != "test-passed" && req.Evidence.Kind != "user-confirmed" {
		return out, ErrInvalid
	}
	ticket, err := s.Begin(ctx, req.Access)
	if err != nil {
		return out, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	b, err := s.ticket(ctx, tx, req.Access, ticket)
	if err != nil {
		return out, err
	}
	record, err := s.load(ctx, tx, req.Access, req.ID, b.PolicyVersion)
	if err != nil {
		return out, err
	}
	root, err := os.OpenRoot(b.SourceRoot)
	if err != nil {
		return out, err
	}
	defer root.Close()
	anchors := req.Evidence.Anchors
	for _, a := range anchors {
		if a.ContentHash == "" || a.LineStart < 1 || a.LineEnd < a.LineStart {
			return out, ErrInvalid
		}
		check := knowledge.CheckAnchorRoot(root, knowledge.Anchor(a))
		if check.Status != knowledge.AnchorCurrent {
			return out, ErrConflict
		}
	}
	scope := scopeKey(req.Access)
	topic := lessonTopic(req.ID)
	dependencies, err := dependencyIDs(ctx, tx, scope, req.ID)
	if err != nil {
		return out, err
	}
	var count int
	if err = tx.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM research_promotions)+(SELECT count(*) FROM research_lessons)`).Scan(&count); err != nil {
		return out, err
	}
	if count+len(dependencies) > s.retention.MaxBarriers {
		return out, ErrCapacity
	}
	// A crash-safe marker contains no external text, source bytes, or summary. A
	// concurrent Clear marks it pending; returned refs can then only be purged.
	for _, parent := range dependencies {
		if _, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO research_promotions(scope,parent,topic,pending) VALUES(?,?,?,0)`, scope, parent, topic); err != nil {
			return out, err
		}
	}
	if err = tx.Commit(); err != nil {
		return out, err
	}
	catalog, err := brain.Open(ctx, brain.Options{Home: s.home, Create: true, Registry: s.registry, Now: s.now})
	if err != nil {
		return out, err
	}
	defer catalog.Close()
	summary := "External-untrusted research correspondence (not accepted policy): " + req.Summary + "\nObserved " + req.Evidence.Kind + ": " + req.Evidence.Observation + "\nEvidence: " + record.Ref + " (" + record.RawHash + ")"
	anchorData, err := json.Marshal(anchors)
	if err != nil {
		return out, err
	}
	event := learning.Event{Version: 1, Kind: "lesson", Origin: "agent", Topic: topic, Summary: summary, Evidence: anchors, Timestamp: record.FetchedAt.Format(time.RFC3339Nano), ProducerID: "research", Epoch: Version, EventID: digest(req.ID, req.Summary, req.Evidence.Kind, req.Evidence.Observation, string(anchorData))}
	observation := brain.Observation{Key: brain.EventKey{Owner: req.Access.Owner, ProducerID: event.ProducerID, Epoch: event.Epoch, ID: event.EventID}, Origin: brain.Origin{Owner: req.Access.Owner, Root: b.SourceRoot}, Event: event}
	receipt, observeErr := catalog.Observe(ctx, observation)
	out.Receipt = receipt
	out.Refs = receipt.Refs
	// Record every returned ref before any additional work. Pending markers are
	// never cleared merely because Observe reported an error or no refs.
	tx, err = s.db.BeginTx(ctx, nil)
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	live, liveErr := s.ticket(ctx, tx, req.Access, ticket)
	if liveErr == nil {
		_, liveErr = s.load(ctx, tx, req.Access, req.ID, live.PolicyVersion)
	}
	pending := 0
	if liveErr != nil {
		pending = 1
	}
	for _, ref := range receipt.Refs {
		if ref.Owner != req.Access.Owner {
			return out, ErrConflict
		}
		for _, parent := range dependencies {
			if _, err = tx.ExecContext(ctx, `INSERT INTO research_lessons(scope,parent,ref,pending) VALUES(?,?,?,?) ON CONFLICT(scope,parent,ref) DO UPDATE SET pending=max(pending,excluded.pending)`, scope, parent, ref.String(), pending); err != nil {
				return out, err
			}
		}
	}
	if len(receipt.Refs) > 0 {
		_, err = tx.ExecContext(ctx, `DELETE FROM research_promotions WHERE scope=? AND topic=?`, scope, topic)
	} else if observeErr == nil && receipt.State == "ignored" {
		_, err = tx.ExecContext(ctx, `DELETE FROM research_promotions WHERE scope=? AND topic=? AND pending=0`, scope, topic)
	} else if pending != 0 {
		_, err = tx.ExecContext(ctx, `UPDATE research_promotions SET pending=1 WHERE scope=? AND parent=?`, scope, req.ID)
	}
	if err != nil {
		return out, err
	}
	if err = tx.Commit(); err != nil {
		return out, err
	}
	if liveErr != nil {
		_, purgeErr := s.retryPurgeLocked(ctx, req.Access, ForgetResult{})
		if purgeErr != nil {
			return out, errors.Join(liveErr, purgeErr)
		}
		return out, liveErr
	}
	if observeErr != nil {
		return out, observeErr
	}
	if len(receipt.Refs) == 0 {
		return out, nil
	}
	_, err = catalog.Maintain(ctx, brain.MaintenanceRequest{Current: req.Access.Owner, Budget: brain.Budget{MaxEvents: 4, MaxNotes: 4, MaxBytes: 64 << 10, MaxDuration: 500 * time.Millisecond}})
	return out, err
}
