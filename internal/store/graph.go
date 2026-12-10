package store

import (
	"fmt"
	"strconv"
	"strings"
)

// Symbol is a definition to insert (parent linked by name within the file).
type Symbol struct {
	Name, Kind, Signature    string
	StartLine, EndLine       int
	ParentName               string
	NameOffset, ParentOffset int
	Complexity               int
	Doc                      string
	GoReceiver               string
}

// Resource is a shared value (color/font/path/var) to insert.
type Resource struct {
	Kind, Name, Value string
	Line              int
}

// RawEdge is an unresolved edge: dst is the raw string until resolution runs.
// SrcName (if matching a symbol in the same file) makes the edge symbol-sourced;
// otherwise it is file-sourced.
type RawEdge struct {
	SrcName string
	Kind    string
	Raw     string
	Line    int
}

// Chunk is a text window for FTS (and future embeddings).
type Chunk struct {
	StartLine, EndLine int
	Text               string
}

// ReplaceFileGraph atomically replaces all derived rows for fileID.
func (s *Store) ReplaceFileGraph(fileID int64, syms []Symbol, res []Resource, edges []RawEdge, chunks []Chunk, goPackage ...string) error {
	return s.writeTransaction(func(tx writeRunner) error {
		if err := deleteFileChildren(tx, fileID); err != nil {
			return err
		}
		lastEnd := 0
		overlap, invalid := false, false
		for _, chunk := range chunks {
			if chunk.StartLine <= lastEnd {
				overlap = true
			}
			if chunk.StartLine < 1 || chunk.EndLine < chunk.StartLine {
				invalid = true
			}
			lastEnd = chunk.EndLine
		}
		if overlap || invalid {
			if _, err := tx.Exec(`INSERT INTO meta(key,value) VALUES('reference_cursor_disjoint','false') ON CONFLICT(key) DO UPDATE SET value='false'`); err != nil {
				return err
			}
		}
		if invalid {
			if _, err := tx.Exec(`INSERT INTO meta(key,value) VALUES('reference_cursor_valid','false') ON CONFLICT(key) DO UPDATE SET value='false'`); err != nil {
				return err
			}
		}
		// Batch the row inserts: multi-row statements collapse the per-row CGO and
		// prepare round-trips (the dominant cold-index cost on a large tree) into
		// one per group. Symbol ids are read back by name afterward instead of via
		// per-row LastInsertId; SQLite assigns contiguous rowids in VALUES order, so
		// the id-by-insertion-order mapping (first wins on duplicate names) holds.
		if err := batchInsert(tx,
			`INSERT INTO symbols(file_id,name,kind,signature,start_line,end_line,complexity,doc) VALUES `,
			`(?,?,?,?,?,?,?,?)`, 8, len(syms), func(i int) []any {
				sym := syms[i]
				return []any{fileID, sym.Name, sym.Kind, nullStr(sym.Signature), sym.StartLine, sym.EndLine, sym.Complexity, nullStr(sym.Doc)}
			}); err != nil {
			return err
		}

		nameToID := make(map[string]int64, len(syms))
		insertedIDs := make([]int64, 0, len(syms))
		if len(syms) > 0 {
			rows, err := tx.Query(`SELECT id, name FROM symbols WHERE file_id=? ORDER BY id`, fileID)
			if err != nil {
				return err
			}
			for rows.Next() {
				var id int64
				var name string
				if err := rows.Scan(&id, &name); err != nil {
					rows.Close()
					return err
				}
				insertedIDs = append(insertedIDs, id)
				if _, dup := nameToID[name]; !dup {
					nameToID[name] = id
				} else {
					nameToID[name] = 0
				}
			}
			if err := rows.Err(); err != nil {
				rows.Close()
				return err
			}
			rows.Close() // must fully close before further writes on the same tx
		}
		if _, err := tx.Exec(`DELETE FROM go_conditional_files WHERE file_id=?`, fileID); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM go_file_packages WHERE file_id=?`, fileID); err != nil {
			return err
		}
		if len(goPackage) > 0 && goPackage[0] != "" {
			if _, err := tx.Exec(`INSERT INTO go_file_packages(file_id,package) VALUES (?,?)`, fileID, goPackage[0]); err != nil {
				return err
			}
			if len(goPackage) > 1 {
				if _, err := tx.Exec(`INSERT OR REPLACE INTO go_file_constraints(file_id,expr) VALUES (?,?)`, fileID, goPackage[1]); err != nil {
					return err
				}
			}
			for i, sym := range syms {
				if sym.GoReceiver != "" {
					if _, err := tx.Exec(`INSERT INTO go_method_receivers(symbol_id,receiver) VALUES (?,?)`, insertedIDs[i], sym.GoReceiver); err != nil {
						return err
					}
				}
			}
		}

		owners := make(map[string][]int, len(nameToID))
		for i, sym := range syms {
			owners[sym.Name] = append(owners[sym.Name], i)
		}
		for i, sym := range syms {
			if sym.ParentName == "" {
				continue
			}
			parent, bestWidth, ambiguous := -1, int(^uint(0)>>1), false
			for _, j := range owners[sym.ParentName] {
				candidate := syms[j]
				if i == j || candidate.StartLine > sym.StartLine || candidate.EndLine < sym.EndLine {
					continue
				}
				if sym.ParentOffset != 0 && candidate.NameOffset != sym.ParentOffset {
					continue
				}
				width := candidate.EndLine - candidate.StartLine
				if width < bestWidth {
					parent, bestWidth, ambiguous = j, width, false
				} else if width == bestWidth {
					ambiguous = true
				}
			}
			if parent >= 0 && !ambiguous {
				if _, err := tx.Exec(`UPDATE symbols SET parent_id=? WHERE id=?`, insertedIDs[parent], insertedIDs[i]); err != nil {
					return err
				}
			}
		}

		if err := batchInsert(tx,
			`INSERT INTO resources(kind,name,value,file_id,line) VALUES `,
			`(?,?,?,?,?)`, 5, len(res), func(i int) []any {
				rsc := res[i]
				return []any{rsc.Kind, nullStr(rsc.Name), nullStr(rsc.Value), fileID, rsc.Line}
			}); err != nil {
			return err
		}

		if err := batchInsert(tx,
			`INSERT INTO edges(src_type,src_id,dst_type,dst_id,kind,file_id,line,resolved,raw) VALUES `,
			`(?,?,NULL,NULL,?,?,?,0,?)`, 6, len(edges), func(i int) []any {
				e := edges[i]
				srcType, srcID := "file", fileID
				if e.SrcName != "" {
					if id, ok := nameToID[e.SrcName]; ok && id != 0 {
						srcType, srcID = "symbol", id
					}
				}
				return []any{srcType, srcID, e.Kind, fileID, e.Line, e.Raw}
			}); err != nil {
			return err
		}

		if err := batchInsert(tx,
			`INSERT INTO chunks(file_id,start_line,end_line,text) VALUES `,
			`(?,?,?,?)`, 4, len(chunks), func(i int) []any {
				c := chunks[i]
				return []any{fileID, c.StartLine, c.EndLine, c.Text}
			}); err != nil {
			return err
		}
		if len(chunks) > 0 {
			_, err := tx.Exec(`INSERT INTO meta(key,value)
				SELECT 'vectors_complete','0' WHERE EXISTS
				(SELECT 1 FROM chunks c WHERE c.file_id=? AND `+chunkHasContent+`)
				ON CONFLICT(key) DO UPDATE SET value='0'`, fileID)
			return err
		}
		return nil
	})
}

// batchInsert executes prefix + VALUES for n rows as multi-row statements, each
// bounded to a conservative SQLite parameter limit so no single statement
// exceeds it. group is one row's placeholder list (e.g. "(?,?,?)"); argsPerRow
// is the number of ? it contains; row(i) returns row i's bound values in order.
func batchInsert(tx writeRunner, prefix, group string, argsPerRow, n int, row func(i int) []any) error {
	if n == 0 {
		return nil
	}
	const maxParams = 900 // safe under SQLite's historical 999-variable floor
	perBatch := maxParams / argsPerRow
	if perBatch < 1 {
		perBatch = 1
	}
	for start := 0; start < n; start += perBatch {
		end := start + perBatch
		if end > n {
			end = n
		}
		var sb strings.Builder
		sb.WriteString(prefix)
		vals := make([]any, 0, (end-start)*argsPerRow)
		for i := start; i < end; i++ {
			if i > start {
				sb.WriteByte(',')
			}
			sb.WriteString(group)
			vals = append(vals, row(i)...)
		}
		if _, err := tx.Exec(sb.String(), vals...); err != nil {
			return err
		}
	}
	return nil
}

// SymbolHit is a search/lookup result for a symbol. Signature and EndLine are
// always emitted (no omitempty) so a mixed result set stays a uniform TOON
// table instead of degrading to the verbose per-item form.
type SymbolHit struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	Parent    string `json:"parent"`
	Signature string `json:"signature"`
	File      string `json:"file"`
	Line      int    `json:"line"`
	EndLine   int    `json:"end_line"`
}

// PopulateSymbolParents attaches the indexed lexical owner to search results.
func (s *Store) PopulateSymbolParents(hits []SymbolHit) error {
	for start := 0; start < len(hits); start += 500 {
		end := min(start+500, len(hits))
		args := make([]any, 0, end-start)
		positions := make(map[int64]int, end-start)
		for i := start; i < end; i++ {
			args = append(args, hits[i].ID)
			positions[hits[i].ID] = i
		}
		rows, err := s.sql().Query(`SELECT child.id, parent.name FROM symbols child JOIN symbols parent ON parent.id=child.parent_id WHERE child.id IN (`+strings.TrimRight(strings.Repeat("?,", len(args)), ",")+`)`, args...)
		if err != nil {
			return err
		}
		for rows.Next() {
			var id int64
			var parent string
			if err := rows.Scan(&id, &parent); err != nil {
				rows.Close()
				return err
			}
			if i, ok := positions[id]; ok {
				hits[i].Parent = parent
			}
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

// SymbolsByName returns exact-name matches.
func (s *Store) SymbolsByName(name string, limit int) ([]SymbolHit, error) {
	return s.scanSymbolHits(`
		SELECT sy.id, sy.name, sy.kind, IFNULL(sy.signature,''), f.rel_path, sy.start_line, sy.end_line
		FROM symbols sy JOIN files f ON f.id=sy.file_id
		WHERE sy.name=? ORDER BY f.rel_path, sy.start_line LIMIT ?`, name, limit)
}

// VisitSymbolsByName visits exact matches in deterministic source order.
// Returning false stops the scan without materializing all duplicates.
func (s *Store) VisitSymbolsByName(name string, visit func(SymbolHit) bool) error {
	return s.visitSymbolHits(visit, `
		SELECT sy.id, sy.name, sy.kind, IFNULL(sy.signature,''), f.rel_path, sy.start_line, sy.end_line
		FROM symbols sy JOIN files f ON f.id=sy.file_id
		WHERE sy.name=? ORDER BY f.rel_path, sy.start_line`, name)
}

func (s *Store) visitSymbolHits(visit func(SymbolHit) bool, statement string, args ...any) error {
	rows, err := s.sql().Query(statement, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var h SymbolHit
		if err := rows.Scan(&h.ID, &h.Name, &h.Kind, &h.Signature, &h.File, &h.Line, &h.EndLine); err != nil {
			return err
		}
		if !visit(h) {
			break
		}
	}
	return rows.Err()
}

// VisitSymbolsByOwnerAndName visits all matching lexical members in source order.
func (s *Store) VisitSymbolsByOwnerAndName(owner, name, separator string, visit func(SymbolHit) bool) error {
	return s.visitSymbolHits(visit, `
		WITH RECURSIVE ancestors(child_id, parent_id, path, depth) AS (
			SELECT child.id, parent.parent_id, parent.name, 1
			FROM symbols child JOIN symbols parent ON parent.id=child.parent_id WHERE child.name=?
			UNION ALL
			SELECT a.child_id, parent.parent_id, parent.name || ? || a.path, a.depth+1
			FROM ancestors a JOIN symbols parent ON parent.id=a.parent_id WHERE a.depth < 32
		)
		SELECT sy.id, sy.name, sy.kind, IFNULL(sy.signature,''), f.rel_path, sy.start_line, sy.end_line
		FROM ancestors a JOIN symbols sy ON sy.id=a.child_id JOIN files f ON f.id=sy.file_id
		WHERE a.path=? ORDER BY f.rel_path, sy.start_line`, name, separator, owner)
}

// SymbolsByOwnerAndName resolves a member against its indexed lexical owner.
func (s *Store) SymbolsByOwnerAndName(owner, name, separator string, limit int) ([]SymbolHit, error) {
	return s.scanSymbolHits(`
		WITH RECURSIVE ancestors(child_id, parent_id, path, depth) AS (
			SELECT child.id, parent.parent_id, parent.name, 1
			FROM symbols child JOIN symbols parent ON parent.id=child.parent_id WHERE child.name=?
			UNION ALL
			SELECT a.child_id, parent.parent_id, parent.name || ? || a.path, a.depth+1
			FROM ancestors a JOIN symbols parent ON parent.id=a.parent_id WHERE a.depth < 32
		)
		SELECT sy.id, sy.name, sy.kind, IFNULL(sy.signature,''), f.rel_path, sy.start_line, sy.end_line
		FROM ancestors a JOIN symbols sy ON sy.id=a.child_id JOIN files f ON f.id=sy.file_id
		WHERE a.path=? ORDER BY f.rel_path, sy.start_line LIMIT ?`, name, separator, owner, limit)
}

// SearchSymbols runs an FTS5 phrase query over symbol names/signatures.
func (s *Store) SearchSymbols(query string, limit int) ([]SymbolHit, error) {
	return s.scanSymbolHits(`
		SELECT sy.id, sy.name, sy.kind, IFNULL(sy.signature,''), f.rel_path, sy.start_line, sy.end_line
		FROM fts_symbols ft JOIN symbols sy ON sy.id=ft.rowid JOIN files f ON f.id=sy.file_id
		WHERE fts_symbols MATCH ? ORDER BY rank, sy.name LIMIT ?`, ftsQuote(query), limit)
}

// SymbolsBySubstring returns symbols whose name contains query (case-
// insensitive). It catches camelCase/snake_case components the FTS tokenizer
// keeps whole, e.g. "cloud" finding "updateCloudClient". Shortest names rank
// first, so the closest match leads. Used as a recall fallback after FTS.
func (s *Store) SymbolsBySubstring(query string, limit int) ([]SymbolHit, error) {
	esc := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	like := "%" + esc.Replace(query) + "%"
	return s.scanSymbolHits(`
		SELECT sy.id, sy.name, sy.kind, IFNULL(sy.signature,''), f.rel_path, sy.start_line, sy.end_line
		FROM symbols sy JOIN files f ON f.id=sy.file_id
		WHERE sy.name LIKE ? ESCAPE '\' ORDER BY length(sy.name), f.rel_path, sy.start_line LIMIT ?`, like, limit)
}

// DistinctSymbolNamesByLength returns distinct symbol names whose character
// length is within [minLen, maxLen], the candidate set for find's typo-tolerant
// fallback. Bounded so a huge repo cannot make the fuzzy scan unbounded.
func (s *Store) DistinctSymbolNamesByLength(minLen, maxLen int) ([]string, error) {
	if minLen < 1 {
		minLen = 1
	}
	rows, err := s.sql().Query(`SELECT DISTINCT name FROM symbols WHERE length(name) BETWEEN ? AND ? ORDER BY name LIMIT 20000`, minLen, maxLen)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// SymbolSpan is a code definition's line range, used to find the function or
// type that encloses a usage line.
type SymbolSpan struct {
	Name      string
	Kind      string
	StartLine int
	EndLine   int
}

// SymbolSpans returns the definitions in a file (by repo-relative path) ordered
// by start line, so a caller can locate the innermost one enclosing a line.
func (s *Store) SymbolSpans(relPath string) ([]SymbolSpan, error) {
	rows, err := s.sql().Query(`
		SELECT sy.name, sy.kind, sy.start_line, sy.end_line
		FROM symbols sy JOIN files f ON f.id=sy.file_id
		WHERE f.rel_path=? ORDER BY sy.start_line`, relPath)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SymbolSpan
	for rows.Next() {
		var sp SymbolSpan
		if err := rows.Scan(&sp.Name, &sp.Kind, &sp.StartLine, &sp.EndLine); err != nil {
			return nil, err
		}
		out = append(out, sp)
	}
	return out, rows.Err()
}

// SymbolByID returns a single symbol.
func (s *Store) SymbolByID(id int64) (SymbolHit, bool, error) {
	hits, err := s.scanSymbolHits(`
		SELECT sy.id, sy.name, sy.kind, IFNULL(sy.signature,''), f.rel_path, sy.start_line, sy.end_line
		FROM symbols sy JOIN files f ON f.id=sy.file_id WHERE sy.id=?`, id)
	if err != nil || len(hits) == 0 {
		return SymbolHit{}, false, err
	}
	return hits[0], true, nil
}

func (s *Store) scanSymbolHits(q string, args ...any) ([]SymbolHit, error) {
	rows, err := s.sql().Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SymbolHit
	for rows.Next() {
		var h SymbolHit
		if err := rows.Scan(&h.ID, &h.Name, &h.Kind, &h.Signature, &h.File, &h.Line, &h.EndLine); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// ChunkHit is a full-text search result over file content.
type ChunkHit struct {
	File      string `json:"file"`
	StartLine int    `json:"start_line"`
	EndLine   int    `json:"end_line"`
	// omitempty so --compact (which clears snippets) drops the column entirely
	// rather than emitting an empty one for every row.
	Snippet string `json:"snippet,omitempty"`
}

// SearchChunks runs an FTS5 query over text chunks, returning highlighted
// snippets. It merges three match tiers in precision order -- the exact phrase,
// then all terms (AND), then any term (OR) -- deduping by chunk and capping at
// limit. When the FTS tiers leave slots unfilled it appends a substring
// fallback, so a query for "battery" still recalls chunks that only contain the
// compound "batteryChargeLevel", which the FTS tokenizer keeps whole.
func (s *Store) SearchChunks(query string, limit int) ([]ChunkHit, error) {
	seen := map[string]bool{}
	var out []ChunkHit
	push := func(h ChunkHit) bool {
		key := h.File + "\x00" + strconv.Itoa(h.StartLine)
		if seen[key] {
			return false
		}
		seen[key] = true
		out = append(out, h)
		return len(out) >= limit
	}
	for _, m := range ftsMatchTiers(query) {
		hits, err := s.searchChunksMatch(m, limit)
		if err != nil {
			return nil, err
		}
		for _, h := range hits {
			if push(h) {
				return out, nil
			}
		}
	}
	if len(out) < limit {
		terms := searchTerms(query)
		matches, err := s.chunksBySubstring(terms, limit)
		if err != nil {
			return nil, err
		}
		for _, m := range matches {
			if push(ChunkHit{File: m.File, StartLine: m.StartLine, EndLine: m.EndLine, Snippet: substringSnippet(m.Text, terms)}) {
				return out, nil
			}
		}
	}
	return out, nil
}

// ChunksByPathTerms returns a representative (first) chunk for each file whose
// path contains one of terms. It surfaces files named after the searched
// concept -- stash-download.sh for "download" -- even when their content does
// not lexically match the query, which pure FTS-over-text ranking misses.
func (s *Store) ChunksByPathTerms(terms []string, limit int) ([]ChunkHit, error) {
	if len(terms) == 0 {
		return nil, nil
	}
	esc := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	where := make([]string, 0, len(terms))
	args := make([]any, 0, len(terms)+1)
	for _, t := range terms {
		where = append(where, `lower(f.rel_path) LIKE ? ESCAPE '\'`)
		args = append(args, "%"+esc.Replace(strings.ToLower(t))+"%")
	}
	args = append(args, limit)
	rows, err := s.sql().Query(`
		SELECT f.rel_path, c.start_line, c.end_line, c.text
		FROM files f JOIN chunks c ON c.file_id = f.id
		WHERE (`+strings.Join(where, " OR ")+`)
		  AND c.start_line = (SELECT min(c2.start_line) FROM chunks c2 WHERE c2.file_id = f.id)
		ORDER BY f.rel_path LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ChunkHit
	for rows.Next() {
		var h ChunkHit
		var text string
		if err := rows.Scan(&h.File, &h.StartLine, &h.EndLine, &text); err != nil {
			return nil, err
		}
		for _, line := range strings.Split(text, "\n") {
			if t := strings.TrimSpace(line); t != "" {
				if len(t) > 100 {
					t = t[:100]
				}
				h.Snippet = t
				break
			}
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// ftsMatchTiers returns FTS match strings in precision order: the exact phrase,
// then all terms (AND), then any term (OR). Only multi-term queries add the
// AND/OR tiers.
func ftsMatchTiers(query string) []string {
	matches := []string{ftsQuote(query)}
	if terms := ftsTerms(query); len(terms) > 1 {
		matches = append(matches, strings.Join(terms, " "), strings.Join(terms, " OR "))
	}
	return matches
}

func (s *Store) searchChunksMatch(match string, limit int) ([]ChunkHit, error) {
	rows, err := s.sql().Query(`
		SELECT f.rel_path, c.start_line, c.end_line, snippet(fts_chunks,0,'[',']',' … ',12)
		FROM fts_chunks ft JOIN chunks c ON c.id=ft.rowid JOIN files f ON f.id=c.file_id
		WHERE fts_chunks MATCH ? ORDER BY rank LIMIT ?`, match, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ChunkHit
	for rows.Next() {
		var h ChunkHit
		if err := rows.Scan(&h.File, &h.StartLine, &h.EndLine, &h.Snippet); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// ChunkBody is a matched chunk with its full text and starting line, so a caller
// can pinpoint the exact lines a term appears on (SearchChunks returns only a
// truncated snippet).
type ChunkBody struct {
	File      string
	StartLine int
	Text      string
	ID        int64 `json:"-"`
}

// ReferenceChunks returns literal matches in stable source order. Unlike general
// search, identifier references cannot be ranked or limited before collection.
func (s *Store) ReferenceChunks(name string) ([]ChunkBody, error) {
	var out []ChunkBody
	err := s.WalkReferenceChunks(name, func(chunk ChunkBody) (bool, error) {
		out = append(out, chunk)
		return true, nil
	})
	return out, err
}

// WalkReferenceChunksInFile visits the same matches as WalkReferenceChunks,
// restricted to one file, so callers can reconstruct that file's dedup state.
func (s *Store) WalkReferenceChunksInFile(file, name string, visit func(ChunkBody) (bool, error)) error {
	query := `SELECT f.rel_path,c.start_line,c.text,c.id FROM chunks c JOIN files f ON f.id=c.file_id WHERE f.rel_path=? AND instr(c.text,?)>0 ORDER BY c.start_line,c.id`
	args := []any{normalizeRel(file), name}
	if referenceTermIndexed(name) {
		query = `SELECT f.rel_path,c.start_line,c.text,c.id FROM fts_chunks ft JOIN chunks c ON c.id=ft.rowid JOIN files f ON f.id=c.file_id WHERE f.rel_path=? AND fts_chunks MATCH ? AND instr(c.text,?)>0 ORDER BY c.start_line,c.id`
		args = []any{normalizeRel(file), ftsQuote(name), name}
	}
	rows, err := s.sql().Query(query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var chunk ChunkBody
		if err := rows.Scan(&chunk.File, &chunk.StartLine, &chunk.Text, &chunk.ID); err != nil {
			return err
		}
		more, err := visit(chunk)
		if err != nil || !more {
			return err
		}
	}
	return rows.Err()
}

// WalkReferenceChunks visits literal matches in stable order and stops when
// visit returns false, without retaining the entire result set in memory.
func (s *Store) WalkReferenceChunks(name string, visit func(ChunkBody) (bool, error)) error {
	return s.WalkReferenceChunksWithOffsetHint(name, 0, visit)
}

// WalkReferenceChunksWithOffsetHint treats offset as an estimate only; it does
// not skip matches. The caller still verifies and counts every returned site.
func (s *Store) WalkReferenceChunksWithOffsetHint(name string, offset int, visit func(ChunkBody) (bool, error)) error {
	return s.walkReferenceChunks(name, "", 0, 0, offset, visit)
}

// WalkReferenceChunksFrom resumes at the chunk containing the given source
// position, inclusive. The caller must filter positions inside that chunk.
func (s *Store) WalkReferenceChunksFrom(name, file string, startLine int, visit func(ChunkBody) (bool, error)) error {
	if file == "" || startLine < 1 {
		return fmt.Errorf("invalid reference chunk position")
	}
	return s.walkReferenceChunks(name, file, startLine, 0, 0, visit)
}

func (s *Store) WalkReferenceChunksFromID(name, file string, startLine int, id int64, visit func(ChunkBody) (bool, error)) error {
	if file == "" || startLine < 1 || id < 0 {
		return fmt.Errorf("invalid reference chunk position")
	}
	return s.walkReferenceChunks(name, file, startLine, id, 0, visit)
}

func (s *Store) walkReferenceChunks(name, file string, startLine int, startID int64, offset int, visit func(ChunkBody) (bool, error)) error {
	indexed := referenceTermIndexed(name)
	// Stream a bounded ordered prefix for dense matches; switch to FTS when the
	// prefix is sparse so rare terms do not require a full ordered index scan.
	match := `instr(c.text,?)>0`
	prefixArgs := []any{name}
	if indexed {
		match += ` AND EXISTS (SELECT 1 FROM fts_chunks WHERE rowid=c.id AND fts_chunks MATCH ?)`
		prefixArgs = append(prefixArgs, ftsQuote(name))
	}
	where := ""
	if file != "" {
		where = `WHERE (f.rel_path,c.start_line,c.id)>=(?,?,?)`
		prefixArgs = append(prefixArgs, file, startLine, startID)
	}
	rows, err := s.sql().Query(`SELECT f.rel_path,c.start_line,c.id,c.text,`+match+`
		FROM files f CROSS JOIN chunks c INDEXED BY idx_chunks_file_line ON c.file_id=f.id
		`+where+` ORDER BY f.rel_path,c.start_line,c.id LIMIT 2048`, prefixArgs...)
	if err != nil {
		return err
	}
	var lastFile string
	var lastLine int
	var lastID int64
	count := 0
	matches := 0
	occurrences := 0
	for rows.Next() {
		var chunk ChunkBody
		var id int64
		var matched bool
		if err := rows.Scan(&chunk.File, &chunk.StartLine, &id, &chunk.Text, &matched); err != nil {
			rows.Close()
			return err
		}
		count++
		chunk.ID = id
		lastFile, lastLine, lastID = chunk.File, chunk.StartLine, id
		if matched {
			matches++
			occurrences += strings.Count(chunk.Text, name)
			more, err := visit(chunk)
			if err != nil || !more {
				rows.Close()
				return err
			}
		}
		if count == 128 && offset > 0 && occurrences < offset/16 {
			break
		}
		if count%128 == 0 && matches*4 < count {
			break
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if count < 128 {
		return nil
	}
	query := `SELECT f.rel_path,c.start_line,c.text,c.id FROM chunks c
		JOIN files f ON f.id=c.file_id WHERE instr(c.text,?)>0 AND (f.rel_path,c.start_line,c.id)>(?,?,?)
		ORDER BY f.rel_path,c.start_line,c.id`
	args := []any{name, lastFile, lastLine, lastID}
	if indexed {
		query = `SELECT f.rel_path,c.start_line,c.text,c.id FROM fts_chunks ft
			JOIN chunks c ON c.id=ft.rowid JOIN files f ON f.id=c.file_id
			WHERE fts_chunks MATCH ? AND instr(c.text,?)>0 AND (f.rel_path,c.start_line,c.id)>(?,?,?)
			ORDER BY f.rel_path,c.start_line,c.id`
		args = []any{ftsQuote(name), name, lastFile, lastLine, lastID}
	}
	rows, err = s.sql().Query(query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var chunk ChunkBody
		if err := rows.Scan(&chunk.File, &chunk.StartLine, &chunk.Text, &chunk.ID); err != nil {
			return err
		}
		more, err := visit(chunk)
		if err != nil {
			return err
		}
		if !more {
			return nil
		}
	}
	return rows.Err()
}

func referenceTermIndexed(name string) bool {
	indexed := false
	for _, r := range name {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			indexed = true
		} else if r != '_' {
			indexed = false
			break
		}
	}
	return indexed
}

// MayHaveReferenceBindings reports whether any indexed file can contain an
// import binding understood by the reference resolver.
func (s *Store) MayHaveReferenceBindings(includePython bool) (bool, error) {
	var exists bool
	err := s.sql().QueryRow(`SELECT EXISTS (SELECT 1 FROM files WHERE
		rel_path GLOB '*.js' OR rel_path GLOB '*.jsx' OR rel_path GLOB '*.mjs' OR
		rel_path GLOB '*.cjs' OR rel_path GLOB '*.ts' OR rel_path GLOB '*.tsx' OR
		rel_path GLOB '*.mts' OR rel_path GLOB '*.cts' OR (? AND (rel_path GLOB '*.py' OR rel_path GLOB '*.pyw')))`, includePython).Scan(&exists)
	return exists, err
}

// ReferenceBindingFiles finds files containing both a name and an import or
// export, even when the statement spans multiple indexed chunks.
func (s *Store) ReferenceBindingFiles(name string) ([]string, error) {
	from := `chunks c`
	where := `instr(c.text,?)>0`
	args := []any{name}
	if referenceTermIndexed(name) {
		from = `fts_chunks ft JOIN chunks c ON c.id=ft.rowid`
		where = `fts_chunks MATCH ? AND instr(c.text,?)>0`
		args = []any{ftsQuote(name), name}
	}
	rows, err := s.sql().Query(`WITH matching_files AS MATERIALIZED (
		SELECT DISTINCT c.file_id FROM `+from+` WHERE `+where+`
	) SELECT f.rel_path FROM matching_files m JOIN files f ON f.id=m.file_id
		WHERE EXISTS (SELECT 1 FROM chunks c2 WHERE c2.file_id=m.file_id
			AND (instr(c2.text,'import')>0 OR instr(c2.text,'export')>0)) ORDER BY f.rel_path`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var file string
		if err := rows.Scan(&file); err != nil {
			return nil, err
		}
		out = append(out, file)
	}
	return out, rows.Err()
}

// ReferenceWildcardExportFiles finds potential export-star statements even
// when the export keyword and star are in separate chunks.
func (s *Store) ReferenceWildcardExportFiles() ([]string, error) {
	rows, err := s.sql().Query(`WITH export_files AS MATERIALIZED (
		SELECT DISTINCT c.file_id FROM fts_chunks ft JOIN chunks c ON c.id=ft.rowid
		WHERE fts_chunks MATCH ? AND instr(c.text,'export')>0
	) SELECT f.rel_path FROM export_files e JOIN files f ON f.id=e.file_id
		WHERE EXISTS (SELECT 1 FROM chunks c2 WHERE c2.file_id=e.file_id AND instr(c2.text,'*')>0)
		ORDER BY f.rel_path`, ftsQuote("export"))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var files []string
	for rows.Next() {
		var file string
		if err := rows.Scan(&file); err != nil {
			return nil, err
		}
		files = append(files, file)
	}
	return files, rows.Err()
}

// WalkChunkTextInFile visits matching chunks without buffering the file.
func (s *Store) WalkChunkTextInFile(file, text string, visit func(ChunkBody) (bool, error)) error {
	return s.WalkChunkTextInFileFrom(file, text, 0, visit)
}

func (s *Store) WalkChunkTextInFileFrom(file, text string, startLine int, visit func(ChunkBody) (bool, error)) error {
	query := `SELECT f.rel_path,c.start_line,c.text,c.id FROM chunks c JOIN files f ON f.id=c.file_id WHERE f.rel_path=? AND instr(lower(c.text),lower(?))>0 ORDER BY c.start_line,c.id`
	args := []any{normalizeRel(file), text}
	if startLine > 0 {
		query = `SELECT f.rel_path,c.start_line,c.text,c.id FROM chunks c JOIN files f ON f.id=c.file_id WHERE f.rel_path=? AND c.start_line>=? AND instr(lower(c.text),lower(?))>0 ORDER BY c.start_line,c.id`
		args = []any{normalizeRel(file), startLine, text}
	}
	rows, err := s.sql().Query(query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var chunk ChunkBody
		if err := rows.Scan(&chunk.File, &chunk.StartLine, &chunk.Text, &chunk.ID); err != nil {
			return err
		}
		more, err := visit(chunk)
		if err != nil {
			return err
		}
		if !more {
			return nil
		}
	}
	return rows.Err()
}

// SearchChunkText runs the same tiered, merged FTS query as SearchChunks, with
// the same substring fallback, but returns each matched chunk's full text
// instead of a snippet.
func (s *Store) SearchChunkText(query string, limit int) ([]ChunkBody, error) {
	seen := map[string]bool{}
	var out []ChunkBody
	push := func(c ChunkBody) bool {
		key := c.File + "\x00" + strconv.Itoa(c.StartLine)
		if seen[key] {
			return false
		}
		seen[key] = true
		out = append(out, c)
		return len(out) >= limit
	}
	for _, match := range ftsMatchTiers(query) {
		hits, err := s.searchChunkTextMatch(match, limit)
		if err != nil {
			return nil, err
		}
		for _, c := range hits {
			if push(c) {
				return out, nil
			}
		}
	}
	if len(out) < limit {
		matches, err := s.chunksBySubstring(searchTerms(query), limit)
		if err != nil {
			return nil, err
		}
		for _, m := range matches {
			if push(ChunkBody{File: m.File, StartLine: m.StartLine, Text: m.Text}) {
				return out, nil
			}
		}
	}
	return out, nil
}

func (s *Store) searchChunkTextMatch(match string, limit int) ([]ChunkBody, error) {
	rows, err := s.sql().Query(`
		SELECT f.rel_path, c.start_line, c.text
		FROM fts_chunks ft JOIN chunks c ON c.id=ft.rowid JOIN files f ON f.id=c.file_id
		WHERE fts_chunks MATCH ? ORDER BY rank LIMIT ?`, match, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ChunkBody
	for rows.Next() {
		var c ChunkBody
		if err := rows.Scan(&c.File, &c.StartLine, &c.Text); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// chunkMatch is a chunk located by literal substring rather than FTS.
type chunkMatch struct {
	File      string
	StartLine int
	EndLine   int
	Text      string
}

// chunksBySubstring finds chunks whose text contains every term as a literal
// substring (case-insensitive), shortest chunk first. It catches component words
// the FTS tokenizer keeps inside a compound identifier, e.g. "battery" in
// "batteryChargeLevel", mirroring SymbolsBySubstring. instr keeps the match
// literal, so identifier characters like '_' are not treated as wildcards.
func (s *Store) chunksBySubstring(terms []string, limit int) ([]chunkMatch, error) {
	if len(terms) == 0 {
		return nil, nil
	}
	where := make([]string, len(terms))
	args := make([]any, 0, len(terms)+1)
	for i, t := range terms {
		where[i] = "instr(lower(c.text), ?) > 0"
		args = append(args, strings.ToLower(t))
	}
	args = append(args, limit)
	rows, err := s.sql().Query(`
		SELECT f.rel_path, c.start_line, c.end_line, c.text
		FROM chunks c JOIN files f ON f.id=c.file_id
		WHERE `+strings.Join(where, " AND ")+`
		ORDER BY length(c.text) LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []chunkMatch
	for rows.Next() {
		var m chunkMatch
		if err := rows.Scan(&m.File, &m.StartLine, &m.EndLine, &m.Text); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// substringSnippet returns a short window of text around the first matching term,
// padded with ellipses, for substring hits that have no FTS match to highlight.
func substringSnippet(text string, terms []string) string {
	low := strings.ToLower(text)
	idx := len(text)
	for _, t := range terms {
		if p := strings.Index(low, strings.ToLower(t)); p >= 0 && p < idx {
			idx = p
		}
	}
	if idx == len(text) {
		idx = 0
	}
	const pad = 60
	start, end := idx-pad, idx+pad
	if start < 0 {
		start = 0
	}
	if end > len(text) {
		end = len(text)
	}
	snip := strings.TrimSpace(strings.ToValidUTF8(text[start:end], ""))
	if start > 0 {
		snip = " … " + snip
	}
	if end < len(text) {
		snip += " … "
	}
	return snip
}

// ftsQuote wraps a user query as a single FTS5 phrase, escaping embedded quotes,
// so arbitrary input cannot trigger FTS query-syntax errors.
func ftsQuote(q string) string {
	return `"` + strings.ReplaceAll(q, `"`, `""`) + `"`
}

// ftsStop are common words dropped from the term-level search fallback so they
// neither over-constrain the AND pass nor dominate the OR pass.
var ftsStop = map[string]bool{
	"the": true, "a": true, "an": true, "of": true, "to": true, "in": true,
	"is": true, "for": true, "and": true, "or": true, "on": true, "with": true,
}

// searchTerms splits a query into meaningful raw terms, dropping very short
// tokens and stopwords. It underlies both the FTS term tiers and the substring
// fallback, which needs the terms unquoted for a literal instr match.
func searchTerms(q string) []string {
	var out []string
	for _, f := range strings.Fields(q) {
		if len(f) < 2 || ftsStop[strings.ToLower(f)] {
			continue
		}
		out = append(out, f)
	}
	return out
}

// ftsTerms quotes each raw term for the AND/OR fallback used when the exact
// phrase matches nothing, so punctuation cannot trigger an FTS syntax error.
func ftsTerms(q string) []string {
	raw := searchTerms(q)
	out := make([]string, len(raw))
	for i, f := range raw {
		out[i] = `"` + strings.ReplaceAll(f, `"`, `""`) + `"`
	}
	return out
}
