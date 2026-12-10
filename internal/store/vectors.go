package store

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	sqlite_vec "github.com/asg017/sqlite-vec-go-bindings/cgo"
)

// init registers the sqlite-vec extension on all future SQLite connections.
func init() { sqlite_vec.Auto() }

// ChunkText is a chunk id paired with its text, for embedding.
type ChunkText struct {
	ID   int64
	Text string
}

// EnableVectors creates the vec0 table for the given embedding dimension,
// recreating it if the dimension changed (e.g. a different embedding model).
func (s *Store) EnableVectors(dim int, model string) error {
	if cur, _ := s.GetMeta("embed_dim"); cur != "" && cur != strconv.Itoa(dim) {
		if err := s.ResetVectors(); err != nil {
			return err
		}
	}
	q := fmt.Sprintf(`CREATE VIRTUAL TABLE IF NOT EXISTS vec_chunks USING vec0(embedding float[%d])`, dim)
	if _, err := s.sql().Exec(q); err != nil {
		return err
	}
	for _, stmt := range []string{
		fmt.Sprintf(`CREATE VIRTUAL TABLE IF NOT EXISTS vec_extra_windows USING vec0(embedding float[%d])`, dim),
		`CREATE TABLE IF NOT EXISTS vec_primary_offsets (chunk_id INTEGER PRIMARY KEY, start_byte INTEGER NOT NULL, end_byte INTEGER NOT NULL, start_line INTEGER NOT NULL, end_line INTEGER NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS vec_window_offsets (id INTEGER PRIMARY KEY, chunk_id INTEGER NOT NULL, start_byte INTEGER NOT NULL, end_byte INTEGER NOT NULL, start_line INTEGER NOT NULL, end_line INTEGER NOT NULL)`,
		`CREATE INDEX IF NOT EXISTS vec_window_offsets_chunk ON vec_window_offsets(chunk_id)`,
	} {
		if _, err := s.sql().Exec(stmt); err != nil {
			return err
		}
	}
	if err := s.SetMeta("embed_dim", strconv.Itoa(dim)); err != nil {
		return err
	}
	return s.SetMeta("embed_model", model)
}

// VectorsInitialized reports whether the physical vec0 table exists. It is for
// embedding writers; readers must use VectorsReady.
func (s *Store) VectorsInitialized() bool {
	var n int
	err := s.sql().QueryRow(`SELECT count(*) FROM sqlite_master WHERE type='table' AND name='vec_chunks'`).Scan(&n)
	return err == nil && n > 0
}

// VectorsReady reports whether a usable vector index exists. Partial coverage
// counts: on a large repo the embedding backlog is rarely empty, and gating
// semantic search on a fully drained backlog switched it off for exactly the
// repos that need it most. Chunks that lack a vector are simply not vector-
// matched yet; lexical ranking still covers them.
func (s *Store) VectorsReady() bool {
	if !s.VectorsInitialized() {
		return false
	}
	var n int
	err := s.sql().QueryRow(`SELECT count(*) FROM (SELECT rowid FROM vec_chunks LIMIT 1)`).Scan(&n)
	return err == nil && n > 0
}

// VectorsComplete reports whether every indexed chunk has an embedding.
func (s *Store) VectorsComplete() bool {
	complete, err := s.GetMeta("vectors_complete")
	return err == nil && complete == "1" && s.VectorsInitialized()
}

// ResetVectors removes embeddings and their model/dimension metadata so every
// current chunk is re-embedded after an embedding model change.
func (s *Store) ResetVectors() error {
	for _, table := range []string{"vec_chunks", "vec_extra_windows", "vec_primary_offsets", "vec_window_offsets"} {
		if _, err := s.sql().Exec(`DROP TABLE IF EXISTS ` + table); err != nil {
			return err
		}
	}
	if err := s.SetMeta("embed_dim", ""); err != nil {
		return err
	}
	if err := s.SetMeta("embed_model", ""); err != nil {
		return err
	}
	return s.SetMeta("vectors_complete", "0")
}

// UpsertChunkVector stores (or replaces) the embedding for a chunk.
func (s *Store) UpsertChunkVector(chunkID int64, vec []float32) error {
	b, err := sqlite_vec.SerializeFloat32(vec)
	if err != nil {
		return err
	}
	_, err = s.sql().Exec(`INSERT OR REPLACE INTO vec_chunks(rowid, embedding) VALUES(?,?)`, chunkID, b)
	return err
}

type VectorWindow struct {
	Start, End int
	Vector     []float32
}

func (s *Store) UpsertChunkVectorWindows(chunkID int64, windows []VectorWindow) error {
	if len(windows) == 0 {
		return fmt.Errorf("no embedding windows")
	}
	return s.writeTransaction(func(tx writeRunner) error {
		var text string
		if err := tx.QueryRow(`SELECT text FROM chunks WHERE id=?`, chunkID).Scan(&text); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM vec_extra_windows WHERE rowid IN (SELECT id FROM vec_window_offsets WHERE chunk_id=?)`, chunkID); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM vec_window_offsets WHERE chunk_id=?`, chunkID); err != nil {
			return err
		}
		cursor, line := 0, 0
		validUTF8 := utf8.ValidString(text)
		for i, w := range windows {
			if w.Start < cursor || w.End <= w.Start || w.End > len(text) {
				return fmt.Errorf("invalid embedding window")
			}
			if validUTF8 && (!utf8.RuneStart(text[w.Start]) || (w.End < len(text) && !utf8.RuneStart(text[w.End]))) {
				return fmt.Errorf("embedding window splits a UTF-8 rune")
			}
			if strings.TrimSpace(text[cursor:w.Start]) != "" {
				return fmt.Errorf("embedding windows omit source content")
			}
			if strings.TrimSpace(text[w.Start:w.End]) == "" {
				return fmt.Errorf("content-free embedding window")
			}
			line += strings.Count(text[cursor:w.Start], "\n")
			startLine := line
			line += strings.Count(text[w.Start:w.End], "\n")
			endLine := line
			if text[w.End-1] == '\n' {
				endLine--
			}
			cursor = w.End
			b, err := sqlite_vec.SerializeFloat32(w.Vector)
			if err != nil {
				return err
			}
			if i == 0 {
				if _, err := tx.Exec(`INSERT OR REPLACE INTO vec_chunks(rowid, embedding) VALUES(?,?)`, chunkID, b); err != nil {
					return err
				}
				if _, err := tx.Exec(`INSERT OR REPLACE INTO vec_primary_offsets(chunk_id,start_byte,end_byte,start_line,end_line) VALUES(?,?,?,?,?)`, chunkID, w.Start, w.End, startLine, endLine); err != nil {
					return err
				}
				continue
			}
			res, err := tx.Exec(`INSERT INTO vec_window_offsets(chunk_id,start_byte,end_byte,start_line,end_line) VALUES(?,?,?,?,?)`, chunkID, w.Start, w.End, startLine, endLine)
			if err != nil {
				return err
			}
			id, err := res.LastInsertId()
			if err != nil {
				return err
			}
			if _, err := tx.Exec(`INSERT INTO vec_extra_windows(rowid,embedding) VALUES(?,?)`, id, b); err != nil {
				return err
			}
		}
		if strings.TrimSpace(text[cursor:]) != "" {
			return fmt.Errorf("embedding windows omit source content")
		}
		return nil
	})
}

// VectorSearch returns the k nearest chunks to vec, ordered by distance.
func (s *Store) VectorSearch(vec []float32, k int) ([]ChunkHit, error) {
	if k <= 0 {
		return nil, nil
	}
	b, err := sqlite_vec.SerializeFloat32(vec)
	if err != nil {
		return nil, err
	}
	var hasWindows int
	if err := s.sql().QueryRow(`SELECT count(*) FROM sqlite_master WHERE type='table' AND name='vec_window_offsets'`).Scan(&hasWindows); err != nil {
		return nil, err
	}
	if hasWindows == 0 {
		sql := `SELECT f.rel_path,c.start_line,c.end_line,substr(c.text,1,160) FROM vec_chunks v JOIN chunks c ON c.id=v.rowid JOIN files f ON f.id=c.file_id WHERE v.embedding MATCH ? AND k=? ORDER BY v.distance`
		if k > 4096 {
			sql = `SELECT f.rel_path,c.start_line,c.end_line,substr(c.text,1,160) FROM vec_chunks v JOIN chunks c ON c.id=v.rowid JOIN files f ON f.id=c.file_id ORDER BY vec_distance_l2(v.embedding,?) LIMIT ?`
		}
		rows, err := s.sql().Query(sql, b, k)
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
	type hit struct {
		id                 int64
		file, snippet      string
		startLine, endLine int
		distance           float64
	}
	query := func(sql string, count int) ([]hit, error) {
		rows, err := s.sql().Query(sql, b, count)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var hits []hit
		for rows.Next() {
			var h hit
			if err := rows.Scan(&h.id, &h.file, &h.startLine, &h.endLine, &h.snippet, &h.distance); err != nil {
				return nil, err
			}
			hits = append(hits, h)
		}
		return hits, rows.Err()
	}
	primarySQL := `SELECT c.id,f.rel_path,c.start_line+COALESCE(o.start_line,0),CASE WHEN o.end_line IS NULL THEN c.end_line ELSE c.start_line+o.end_line END,CASE WHEN o.chunk_id IS NULL THEN substr(c.text,1,160) ELSE substr(CAST(substr(CAST(c.text AS BLOB),o.start_byte+1,o.end_byte-o.start_byte) AS TEXT),1,160) END,v.distance FROM vec_chunks v JOIN chunks c ON c.id=v.rowid JOIN files f ON f.id=c.file_id LEFT JOIN vec_primary_offsets o ON o.chunk_id=c.id WHERE v.embedding MATCH ? AND k=? ORDER BY v.distance`
	if k > 4096 {
		primarySQL = `SELECT c.id,f.rel_path,c.start_line+COALESCE(o.start_line,0),CASE WHEN o.end_line IS NULL THEN c.end_line ELSE c.start_line+o.end_line END,CASE WHEN o.chunk_id IS NULL THEN substr(c.text,1,160) ELSE substr(CAST(substr(CAST(c.text AS BLOB),o.start_byte+1,o.end_byte-o.start_byte) AS TEXT),1,160) END,vec_distance_l2(v.embedding,?) AS distance FROM vec_chunks v JOIN chunks c ON c.id=v.rowid JOIN files f ON f.id=c.file_id LEFT JOIN vec_primary_offsets o ON o.chunk_id=c.id ORDER BY distance LIMIT ?`
	}
	primary, err := query(primarySQL, k)
	if err != nil {
		return nil, err
	}
	var extra []hit
	count := min(k, 4096)
	for {
		extra, err = query(`SELECT c.id,f.rel_path,c.start_line+o.start_line,c.start_line+o.end_line,substr(CAST(substr(CAST(c.text AS BLOB),o.start_byte+1,o.end_byte-o.start_byte) AS TEXT),1,160),v.distance FROM vec_extra_windows v JOIN vec_window_offsets o ON o.id=v.rowid JOIN chunks c ON c.id=o.chunk_id JOIN files f ON f.id=c.file_id WHERE v.embedding MATCH ? AND k=? ORDER BY v.distance`, count)
		if err != nil {
			return nil, err
		}
		all := append(append([]hit(nil), primary...), extra...)
		sort.SliceStable(all, func(i, j int) bool { return all[i].distance < all[j].distance })
		seen := make(map[int64]bool)
		cutoff := 0.0
		for _, h := range all {
			if !seen[h.id] {
				seen[h.id] = true
				cutoff = h.distance
				if len(seen) == k {
					break
				}
			}
		}
		if len(extra) < count || (len(seen) >= k && len(extra) > 0 && cutoff <= extra[len(extra)-1].distance) {
			break
		}
		if count == 4096 {
			extra, err = query(`WITH scored AS (SELECT o.id,o.chunk_id,o.start_byte,o.end_byte,o.start_line,o.end_line,vec_distance_l2(v.embedding,?) AS distance FROM vec_extra_windows v JOIN vec_window_offsets o ON o.id=v.rowid), ranked AS (SELECT *,row_number() OVER (PARTITION BY chunk_id ORDER BY distance,id) AS rank FROM scored) SELECT c.id,f.rel_path,c.start_line+r.start_line,c.start_line+r.end_line,substr(CAST(substr(CAST(c.text AS BLOB),r.start_byte+1,r.end_byte-r.start_byte) AS TEXT),1,160),r.distance FROM ranked r JOIN chunks c ON c.id=r.chunk_id JOIN files f ON f.id=c.file_id WHERE r.rank=1 ORDER BY r.distance LIMIT ?`, k)
			if err != nil {
				return nil, err
			}
			break
		}
		count = min(count*2, 4096)
	}
	all := append(primary, extra...)
	sort.SliceStable(all, func(i, j int) bool { return all[i].distance < all[j].distance })
	seen := make(map[int64]bool)
	var out []ChunkHit
	for _, h := range all {
		if seen[h.id] {
			continue
		}
		seen[h.id] = true
		out = append(out, ChunkHit{File: h.file, StartLine: h.startLine, EndLine: h.endLine, Snippet: h.snippet})
		if len(out) == k {
			break
		}
	}
	return out, nil
}

// chunkHasContent excludes content-free chunks from embedding. Such a chunk
// embeds to the model's degenerate mean vector, which ranks nearer an arbitrary
// query than real code does, so a handful of them monopolize every KNN result.
// The chunker no longer emits them; this keeps indexes built by older versions
// from poisoning vector search until they are re-chunked.
// Match Go's strings.TrimSpace so backlog selection and window validation agree.
const chunkWhitespace = `' ' || char(9,10,11,12,13,133,160,5760,8192,8193,8194,8195,8196,8197,8198,8199,8200,8201,8202,8232,8233,8239,8287,12288)`

const chunkHasContent = `trim(c.text, ` + chunkWhitespace + `) <> ''`

// ChunksWithoutVectors returns at most limit chunks that still need an embedding,
// lowest id first. A non-positive limit returns all of them. Embedding a large
// repo means walking ~100k chunks of source text, so callers window the backlog
// instead of materializing every pending chunk body at once. If the vec table
// does not exist yet, every chunk still needs one.
func (s *Store) ChunksWithoutVectors(limit int) ([]ChunkText, error) {
	q := `SELECT c.id, c.text FROM chunks c WHERE ` + chunkHasContent
	if s.VectorsInitialized() {
		q += ` AND c.id NOT IN (SELECT rowid FROM vec_chunks)`
	}
	q += ` ORDER BY c.id`
	args := []any{}
	if limit > 0 {
		q += ` LIMIT ?`
		args = append(args, limit)
	}
	rows, err := s.sql().Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ChunkText
	for rows.Next() {
		var ct ChunkText
		if err := rows.Scan(&ct.ID, &ct.Text); err != nil {
			return nil, err
		}
		out = append(out, ct)
	}
	return out, rows.Err()
}

// CountChunksWithoutVectors reports how much embedding work is still outstanding,
// so a caller can tell the user semantic search is still warming up.
func (s *Store) CountChunksWithoutVectors() (int, error) {
	q := `SELECT count(*) FROM chunks c WHERE ` + chunkHasContent
	if s.VectorsInitialized() {
		q += ` AND c.id NOT IN (SELECT rowid FROM vec_chunks)`
	}
	var n int
	err := s.sql().QueryRow(q).Scan(&n)
	return n, err
}

// CountEmbeddableChunks reports how many chunks are eligible for an embedding, so
// coverage is reported against the work that actually exists rather than against
// every chunk row.
func (s *Store) CountEmbeddableChunks() (int, error) {
	var n int
	err := s.sql().QueryRow(`SELECT count(*) FROM chunks c WHERE ` + chunkHasContent).Scan(&n)
	return n, err
}

// PruneContentFreeVectors drops vectors stored for content-free chunks by an
// older version, so an existing index recovers without a full re-embed. Returns
// the number removed.
func (s *Store) PruneContentFreeVectors() (int, error) {
	if !s.VectorsInitialized() {
		return 0, nil
	}
	res, err := s.sql().Exec(`DELETE FROM vec_chunks WHERE rowid IN
		(SELECT c.id FROM chunks c WHERE NOT (` + chunkHasContent + `))`)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	return int(n), err
}

// deleteChunkVectors removes vectors for a file's chunks (if the table exists),
// keeping the vector index consistent when chunks are replaced or deleted.
func deleteChunkVectors(tx writeRunner, fileID int64) error {
	var n int
	if err := tx.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type='table' AND name='vec_chunks'`).Scan(&n); err != nil || n == 0 {
		return nil
	}
	var windowTables int
	if err := tx.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type='table' AND name='vec_window_offsets'`).Scan(&windowTables); err != nil {
		return err
	}
	if windowTables > 0 {
		if _, err := tx.Exec(`DELETE FROM vec_extra_windows WHERE rowid IN (SELECT id FROM vec_window_offsets WHERE chunk_id IN (SELECT id FROM chunks WHERE file_id=?))`, fileID); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM vec_window_offsets WHERE chunk_id IN (SELECT id FROM chunks WHERE file_id=?)`, fileID); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM vec_primary_offsets WHERE chunk_id IN (SELECT id FROM chunks WHERE file_id=?)`, fileID); err != nil {
			return err
		}
	}
	_, err := tx.Exec(`DELETE FROM vec_chunks WHERE rowid IN (SELECT id FROM chunks WHERE file_id=?)`, fileID)
	return err
}
