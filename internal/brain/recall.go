package brain

import (
	"container/heap"
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"math"
	"sort"
	"strings"
	"unicode"

	"github.com/neur0map/prowl/internal/learning"
)

// Eligibility is expressed before MATCH/distance/LIMIT, never as post-ranking
// owner filtering. The same relation governs all transitive recipe origins.
func (c *Catalog) eligibility(ctx context.Context, tx *sql.Tx, a Access, stale, excludeAutomatic bool) (string, []any, map[Owner]Binding, error) {
	if validOwner(a.Current) {
		current, e := c.registry.LookupTx(ctx, tx, a.Current)
		if e != nil {
			return "", nil, nil, e
		}
		if !allowed(current) {
			return `WITH owners(project,worktree,selected,sharing) AS (VALUES(NULL,NULL,0,0)), eligible AS (SELECT * FROM brain_memory_records WHERE 0) `, nil, map[Owner]Binding{}, nil
		}
	}
	s, e := normalizeSelection(a.Selection, a.Current)
	if e != nil {
		return "", nil, nil, e
	}
	selected, e := c.registry.SelectTx(ctx, tx, a.Current, s)
	if e != nil {
		return "", nil, nil, e
	}
	all := selected
	if a.IncludeReusable {
		all, e = c.registry.SelectTx(ctx, tx, a.Current, Selection{Mode: SelectAll})
		if e != nil {
			return "", nil, nil, e
		}
	}
	chosen := map[Owner]bool{}
	for _, b := range selected {
		chosen[b.Owner] = true
	}
	bindings := map[Owner]Binding{}
	var args []any
	if _, e = tx.ExecContext(ctx, `CREATE TEMP TABLE IF NOT EXISTS brain_memory_access_owners(project TEXT,worktree TEXT,selected INTEGER,sharing INTEGER,PRIMARY KEY(project,worktree));DELETE FROM brain_memory_access_owners`); e != nil {
		return "", nil, nil, e
	}
	for _, b := range all {
		if !allowed(b) {
			continue
		}
		if _, ok := bindings[b.Owner]; ok {
			continue
		}
		bindings[b.Owner] = b
		share := 0
		if b.Policy.ShareReusable {
			share = 1
		}
		sel := 0
		if chosen[b.Owner] {
			sel = 1
		}
		if _, e = tx.ExecContext(ctx, `INSERT INTO brain_memory_access_owners VALUES(?,?,?,?)`, b.Owner.ProjectID, b.Owner.WorktreeID, sel, share); e != nil {
			return "", nil, nil, e
		}
	}
	cte := `WITH RECURSIVE owners AS (SELECT * FROM brain_memory_access_owners), ancestry(child,parent) AS (SELECT child,parent FROM brain_memory_lineage UNION SELECT a.child,l.parent FROM ancestry a JOIN brain_memory_lineage l ON l.child=a.parent), eligible AS (SELECT r.* FROM brain_memory_records r JOIN owners o ON o.project=r.project AND o.worktree=r.worktree WHERE r.state='active' AND (r.expires=0 OR r.expires>?) AND r.status NOT IN ('contested','superseded','observed') AND ((r.scope='project' AND o.selected=1) OR (r.scope='session' AND o.selected=1 AND r.project=? AND r.worktree=? AND r.session<>'' AND r.session=?) OR (r.scope='reusable' AND o.sharing=1 AND ?=1)) AND NOT EXISTS (SELECT 1 FROM ancestry a LEFT JOIN brain_memory_records p ON p.ref=a.parent LEFT JOIN owners po ON po.project=p.project AND po.worktree=p.worktree WHERE a.child=r.ref AND (p.ref IS NULL OR p.state<>'active' OR po.project IS NULL OR po.sharing<>1 OR p.status IN ('contested','superseded') OR (p.expires>0 AND p.expires<=?)))`
	args = append(args, c.now().UnixNano(), a.Current.ProjectID, a.Current.WorktreeID, a.SessionID, boolInt(a.IncludeReusable), c.now().UnixNano())
	if !stale {
		cte += ` AND (r.kind='durable' OR r.freshness NOT IN ('stale','unavailable','expired'))`
	}
	if excludeAutomatic {
		cte += ` AND r.kind='durable'`
	}
	cte += `) `
	return cte, args, bindings, nil
}
func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}
func literalQuery(s string) string {
	parts := strings.FieldsFunc(s, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) && r != '_' })
	if len(parts) > 32 {
		parts = parts[:32]
	}
	for i, p := range parts {
		parts[i] = "\"" + strings.ReplaceAll(p, "\"", "\"\"") + "\""
	}
	return strings.Join(parts, " OR ")
}
func responseBudget(n int) int {
	if n <= 0 {
		return 32 << 10
	}
	if n > 1<<20 {
		return 1 << 20
	}
	return n
}
func (c *Catalog) canonical(ctx context.Context, b Binding, m Memory) (Memory, error) {
	m, _, e := c.canonicalSnapshot(ctx, b, m)
	return m, e
}
func (c *Catalog) canonicalSnapshot(ctx context.Context, b Binding, m Memory) (Memory, []byte, error) {
	doc, data, e := readCanonical(ctx, b, m.Note.Path)
	if e != nil {
		return Memory{}, nil, e
	}
	if hash(data) != m.Note.Hash {
		return Memory{}, nil, ErrConflict
	}
	if doc.Prowl.ID != m.Ref.ID || doc.Prowl.Source != string(m.Kind) {
		return Memory{}, nil, ErrConflict
	}
	m.Document = doc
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
	return m, data, nil
}
func (c *Catalog) Get(ctx context.Context, req GetRequest) (Memory, error) {
	if req.ResponseBytes < 0 {
		return Memory{}, ErrInvalid
	}
	m, e := c.resolveMemory(ctx, req)
	if e != nil {
		return Memory{}, e
	}
	data, e := marshal(m)
	if e != nil {
		return Memory{}, e
	}
	if len(data) > responseBudget(req.ResponseBytes) {
		return Memory{}, ErrCapacity
	}
	return m, nil
}

// GetCanonical returns the exact validated snapshot, independent of display DTO
// budgets. Canonical documents retain the notebook's 4 MiB internal bound.
func (c *Catalog) GetCanonical(ctx context.Context, req GetRequest) (Memory, []byte, error) {
	if req.ResponseBytes < 0 {
		return Memory{}, nil, ErrInvalid
	}
	m, raw, e := c.resolveSnapshot(ctx, req)
	if e != nil {
		return Memory{}, nil, e
	}
	if len(raw) > 4<<20 {
		return Memory{}, nil, ErrCapacity
	}
	return m, raw, nil
}
func (c *Catalog) resolveMemory(ctx context.Context, req GetRequest) (Memory, error) {
	m, _, e := c.resolveSnapshot(ctx, req)
	return m, e
}
func (c *Catalog) resolveSnapshot(ctx context.Context, req GetRequest) (Memory, []byte, error) {
	if _, e := ParseRef(req.Ref.String()); e != nil {
		return Memory{}, nil, e
	}
	a := req.Access
	// Qualified refs recover non-session owners; sessions still require Current.
	if a.Selection.Mode == "" || a.Selection.Mode == SelectCurrent {
		a.Selection = Selection{Mode: SelectProjects, ProjectIDs: []string{req.Ref.Owner.ProjectID}, WorktreeIDs: []string{req.Ref.Owner.WorktreeID}}
	}
	a.IncludeReusable = true
	tx, e := c.db.BeginTx(ctx, nil)
	if e != nil {
		return Memory{}, nil, e
	}
	defer tx.Rollback()
	cte, args, bindings, e := c.eligibility(ctx, tx, a, true, req.ExcludeAutomatic)
	if e != nil {
		return Memory{}, nil, e
	}
	args = append(args, req.Ref.String())
	var raw []byte
	if e = tx.QueryRowContext(ctx, cte+`SELECT data FROM eligible WHERE ref=?`, args...).Scan(&raw); errors.Is(e, sql.ErrNoRows) {
		return Memory{}, nil, ErrNotFound
	} else if e != nil {
		return Memory{}, nil, e
	}
	var m Memory
	if e = json.Unmarshal(raw, &m); e != nil {
		return Memory{}, nil, e
	}
	tx.Rollback()
	m, raw, e = c.canonicalSnapshot(ctx, bindings[m.Ref.Owner], m)
	if e != nil || !c.originsAllowed(ctx, m, bindings) {
		return Memory{}, nil, ErrNotFound
	}
	return m, raw, nil
}

type candidate struct {
	ref   string
	data  []byte
	score float64
}
type topK []candidate

func (h topK) Len() int { return len(h) }
func (h topK) Less(i, j int) bool {
	if h[i].score == h[j].score {
		return h[i].ref > h[j].ref
	}
	return h[i].score < h[j].score
}
func (h topK) Swap(i, j int) { h[i], h[j] = h[j], h[i] }
func (h *topK) Push(v any)   { *h = append(*h, v.(candidate)) }
func (h *topK) Pop() any     { old := *h; n := len(old); x := old[n-1]; *h = old[:n-1]; return x }
func pushCandidate(h *topK, x candidate, k int) {
	if len(*h) < k {
		heap.Push(h, x)
		return
	}
	root := (*h)[0]
	if x.score > root.score || x.score == root.score && x.ref < root.ref {
		(*h)[0] = x
		heap.Fix(h, 0)
	}
}
func normalizedVector(model string, v []float32) ([]float32, error) {
	if strings.TrimSpace(model) == "" || len(model) > 256 || len(v) == 0 || len(v) > 65536 || validateBytes([]byte(model)) != nil {
		return nil, ErrInvalid
	}
	sum := float64(0)
	for _, x := range v {
		f := float64(x)
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return nil, ErrInvalid
		}
		sum += f * f
	}
	if sum == 0 || math.IsInf(sum, 0) {
		return nil, ErrInvalid
	}
	norm := math.Sqrt(sum)
	out := make([]float32, len(v))
	for i, x := range v {
		out[i] = float32(float64(x) / norm)
	}
	return out, nil
}
func encodeVector(v []float32) []byte {
	b := make([]byte, 4*len(v))
	for i, x := range v {
		binary.LittleEndian.PutUint32(b[i*4:], math.Float32bits(x))
	}
	return b
}
func cosine(raw []byte, v []float32) (float64, error) {
	if len(raw) != len(v)*4 {
		return 0, ErrInvalid
	}
	sum := float64(0)
	for i, x := range v {
		f := float64(math.Float32frombits(binary.LittleEndian.Uint32(raw[i*4:])))
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, ErrInvalid
		}
		sum += f * float64(x)
	}
	return sum, nil
}
func (c *Catalog) Recall(ctx context.Context, req RecallRequest) (RecallResult, error) {
	var result RecallResult
	limit := req.Limit
	if limit == 0 {
		limit = 8
	}
	if limit < 1 || limit > 128 || len(req.Query) > 8192 {
		return result, ErrInvalid
	}
	if e := validateBytes([]byte(req.Query)); e != nil {
		return result, e
	}
	var qv []float32
	var e error
	if req.Embedding != nil {
		qv, e = normalizedVector(req.Embedding.ModelID, req.Embedding.Values)
		if e != nil {
			return result, e
		}
	}
	tx, e := c.db.BeginTx(ctx, nil)
	if e != nil {
		return result, e
	}
	defer tx.Rollback()
	cte, args, bindings, e := c.eligibility(ctx, tx, req.Access, req.IncludeStale, req.ExcludeAutomatic)
	if e != nil {
		return result, e
	}
	scan := limit * 16
	if scan < 64 {
		scan = 64
	}
	if scan > 2048 {
		scan = 2048
	}
	candidates := map[string]candidate{}
	query := literalQuery(req.Query)
	sqlQuery := cte + `SELECT r.ref,r.data,0.0 FROM eligible r ORDER BY r.ref LIMIT ?`
	lexargs := append([]any(nil), args...)
	if query != "" {
		sqlQuery = cte + `SELECT r.ref,r.data,-bm25(brain_memory_fts) FROM brain_memory_fts JOIN eligible r ON r.ref=brain_memory_fts.ref WHERE brain_memory_fts MATCH ? ORDER BY bm25(brain_memory_fts),r.ref LIMIT ?`
		lexargs = append(lexargs, query)
	}
	lexargs = append(lexargs, scan+1)
	rows, e := tx.QueryContext(ctx, sqlQuery, lexargs...)
	if e != nil {
		return result, e
	}
	for rows.Next() {
		var x candidate
		if e = rows.Scan(&x.ref, &x.data, &x.score); e != nil {
			rows.Close()
			return result, e
		}
		if len(candidates) >= scan {
			result.More = true
			break
		}
		candidates[x.ref] = x
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return result, e
	}
	if req.Embedding != nil {
		vargs := append([]any(nil), args...)
		vargs = append(vargs, req.Embedding.ModelID, len(qv))
		rows, e = tx.QueryContext(ctx, cte+`SELECT r.ref,r.data,v.vector FROM brain_memory_vectors v JOIN eligible r ON r.ref=v.ref JOIN brain_memory_search s ON s.ref=r.ref WHERE v.model=? AND v.dimension=? AND v.text_hash=s.hash AND v.generation=json_extract(r.data,'$.Note.Generation') ORDER BY r.ref`, vargs...)
		if e != nil {
			return result, e
		}
		h := topK{}
		seen := 0
		for rows.Next() {
			var x candidate
			var raw []byte
			if e = rows.Scan(&x.ref, &x.data, &raw); e != nil {
				rows.Close()
				return result, e
			}
			seen++
			if seen > 10000 {
				result.More = true
				break
			}
			x.score, e = cosine(raw, qv)
			if e != nil {
				rows.Close()
				return result, e
			}
			pushCandidate(&h, x, scan)
		}
		e = rows.Err()
		rows.Close()
		if e != nil {
			return result, e
		}
		for _, x := range h {
			if prior, ok := candidates[x.ref]; ok {
				x.score += prior.score
			}
			candidates[x.ref] = x
		}
	}
	tx.Rollback()
	ranked := make([]candidate, 0, len(candidates))
	for _, x := range candidates {
		ranked = append(ranked, x)
	}
	sort.Slice(ranked, func(i, j int) bool {
		if ranked[i].score == ranked[j].score {
			return ranked[i].ref < ranked[j].ref
		}
		return ranked[i].score > ranked[j].score
	})
	bytes := responseBudget(req.ResponseBytes)
	for _, x := range ranked {
		if e = ctx.Err(); e != nil {
			return result, e
		}
		var m Memory
		if e = json.Unmarshal(x.data, &m); e != nil {
			return result, e
		}
		b := bindings[m.Ref.Owner]
		m, e = c.canonical(ctx, b, m)
		if e != nil {
			continue
		}
		if !req.IncludeStale && m.Record != nil && (m.Record.Freshness == "stale" || m.Record.Freshness == "unavailable" || m.Record.Freshness == "expired") {
			continue
		}
		if !c.originsAllowed(ctx, m, bindings) {
			continue
		}
		raw, e := marshal(m)
		if e != nil {
			return result, e
		}
		if len(result.Memories) >= limit || len(raw) > bytes {
			result.More = true
			continue
		}
		bytes -= len(raw)
		result.Memories = append(result.Memories, m)
	}
	return result, nil
}
