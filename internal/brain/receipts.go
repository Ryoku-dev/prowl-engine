package brain

import (
	"context"
	"database/sql"
	"encoding/json"

	"github.com/neur0map/prowl/internal/learning"
)

func decodeReceipt(r Receipt, state string, refs, result []byte) (Receipt, error) {
	r.More = r.More || state == "accepted" || state == "staged"
	r.State = state
	if state == "staged" {
		r.State = "accepted"
	}
	if e := json.Unmarshal(refs, &r.Refs); e != nil {
		return r, e
	}
	r.Result = nil
	if len(result) > 0 {
		var folded learning.Result
		if e := json.Unmarshal(result, &folded); e != nil {
			return r, e
		}
		r.Result = &folded
	}
	return r, nil
}
func (c *Catalog) receipt(ctx context.Context, key string, r Receipt) (Receipt, error) {
	var state string
	var refs, result []byte
	if e := c.db.QueryRowContext(ctx, `SELECT state,refs,result FROM brain_memory_event_keys WHERE key=?`, key).Scan(&state, &refs, &result); e != nil {
		return r, e
	}
	return decodeReceipt(r, state, refs, result)
}
func (c *Catalog) qualifyResult(result learning.Result, owner Owner) learning.Result {
	if result.ID != "" {
		result.ID = (Ref{owner, result.ID}).String()
	}
	return result
}
func (c *Catalog) updateReceiptTrust(ctx context.Context, tx *sql.Tx, p publication, m Memory) error {
	if p.Event == "" || m.Record == nil {
		return nil
	}
	var raw []byte
	if e := tx.QueryRowContext(ctx, `SELECT result FROM brain_memory_event_keys WHERE key=?`, p.Event).Scan(&raw); e != nil {
		return e
	}
	if len(raw) == 0 {
		return nil
	}
	var result learning.Result
	if e := json.Unmarshal(raw, &result); e != nil {
		return e
	}
	if result.ID != m.Ref.String() {
		return nil
	}
	result.Status = m.Record.Status
	result.Trust = m.Record.Trust
	data, e := marshal(result)
	if e != nil {
		return e
	}
	_, e = tx.ExecContext(ctx, `UPDATE brain_memory_event_keys SET result=? WHERE key=?`, data, p.Event)
	return e
}
