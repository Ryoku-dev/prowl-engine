package brain

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/neur0map/prowl/internal/knowledge"
)

func (c *Catalog) embedNote(ctx context.Context, b Binding, m Memory, doc *knowledge.Document, embedder Embedder, remaining time.Duration) (bool, error) {
	model := embedder.EmbedModelID()
	if _, e := normalizedVector(model, []float32{1}); e != nil {
		return false, e
	}
	if remaining <= 0 {
		return false, nil
	}
	modelCtx, cancel := context.WithTimeout(ctx, remaining)
	vectors, e := embedder.Embed(modelCtx, []string{doc.Title + "\n" + string(doc.Body)})
	cancel()
	if e != nil {
		return false, e
	}
	if len(vectors) != 1 || embedder.EmbedModelID() != model {
		return false, ErrInvalid
	}
	v, e := normalizedVector(model, vectors[0])
	if e != nil {
		return false, e
	}
	unlock, e := c.gate(ctx, b.Owner)
	if e != nil {
		return false, e
	}
	defer unlock()
	_, latest, e := readCanonical(ctx, b, m.Note.Path)
	if e != nil || hash(latest) != m.Note.Hash {
		return false, nil
	}
	tx, e := c.db.BeginTx(ctx, nil)
	if e != nil {
		return false, e
	}
	defer tx.Rollback()
	current, e := c.registry.LookupTx(ctx, tx, b.Owner)
	if e != nil {
		return false, e
	}
	if !allowed(current) || current.PolicyVersion != b.PolicyVersion || m.Scope == ScopeReusable && !current.Policy.ShareReusable {
		return false, nil
	}
	var state string
	var stored []byte
	e = tx.QueryRowContext(ctx, `SELECT state,data FROM brain_memory_records WHERE ref=?`, m.Ref.String()).Scan(&state, &stored)
	if errors.Is(e, sql.ErrNoRows) {
		return false, nil
	}
	if e != nil {
		return false, e
	}
	var actual Memory
	if e = json.Unmarshal(stored, &actual); e != nil {
		return false, e
	}
	if state != "active" || actual.Note.Hash != m.Note.Hash {
		return false, nil
	}
	var dimension int
	e = tx.QueryRowContext(ctx, `SELECT dimension FROM brain_memory_models WHERE model=?`, model).Scan(&dimension)
	if e == nil && dimension != len(v) {
		return false, ErrInvalid
	}
	if e != nil && !errors.Is(e, sql.ErrNoRows) {
		return false, e
	}
	if _, e = tx.ExecContext(ctx, `INSERT OR IGNORE INTO brain_memory_models VALUES(?,?)`, model, len(v)); e != nil {
		return false, e
	}
	if _, e = tx.ExecContext(ctx, `INSERT INTO brain_memory_vectors VALUES(?,?,?,?,?,?) ON CONFLICT(ref,model,dimension) DO UPDATE SET generation=excluded.generation,text_hash=excluded.text_hash,vector=excluded.vector`, m.Ref.String(), m.Note.Generation, m.Note.Hash, model, len(v), encodeVector(v)); e != nil {
		return false, e
	}
	if e = tx.Commit(); e != nil {
		return false, e
	}
	return true, nil
}
