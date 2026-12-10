package store

import (
	"context"
	"database/sql"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"unicode"
)

// KnowledgeText is a rebuildable search projection; canonical documents remain Markdown.
type KnowledgeText struct {
	ID      string
	Path    string
	Title   string
	Summary string
	Body    string
	Hash    string
	Model   string
	Vector  []float32
}

func (s *Store) EnsureKnowledgeSearch(ctx context.Context) error {
	_, err := s.sql().ExecContext(ctx, `CREATE TABLE IF NOT EXISTS knowledge_search (
		id TEXT PRIMARY KEY,path TEXT NOT NULL,title TEXT NOT NULL,summary TEXT NOT NULL,body TEXT NOT NULL,hash TEXT NOT NULL,model TEXT NOT NULL DEFAULT '',vector BLOB);
	CREATE VIRTUAL TABLE IF NOT EXISTS knowledge_search_fts USING fts5(id UNINDEXED,title,summary,body,content='knowledge_search',content_rowid='rowid');
	CREATE TRIGGER IF NOT EXISTS knowledge_search_insert AFTER INSERT ON knowledge_search BEGIN INSERT INTO knowledge_search_fts(rowid,id,title,summary,body) VALUES(new.rowid,new.id,new.title,new.summary,new.body); END;
	CREATE TRIGGER IF NOT EXISTS knowledge_search_delete AFTER DELETE ON knowledge_search BEGIN INSERT INTO knowledge_search_fts(knowledge_search_fts,rowid,id,title,summary,body) VALUES('delete',old.rowid,old.id,old.title,old.summary,old.body); END;
	CREATE TRIGGER IF NOT EXISTS knowledge_search_update AFTER UPDATE ON knowledge_search BEGIN INSERT INTO knowledge_search_fts(knowledge_search_fts,rowid,id,title,summary,body) VALUES('delete',old.rowid,old.id,old.title,old.summary,old.body); INSERT INTO knowledge_search_fts(rowid,id,title,summary,body) VALUES(new.rowid,new.id,new.title,new.summary,new.body); END;`)
	return err
}

func (s *Store) KnowledgeSearchHashes(ctx context.Context) (map[string]string, error) {
	if err := s.EnsureKnowledgeSearch(ctx); err != nil {
		return nil, err
	}
	rows, err := s.sql().QueryContext(ctx, `SELECT id,hash,model FROM knowledge_search`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, hash, model string
		if err := rows.Scan(&id, &hash, &model); err != nil {
			return nil, err
		}
		out[id] = hash + "\x00" + model
	}
	return out, rows.Err()
}

func (s *Store) PutKnowledgeSearch(ctx context.Context, rows []KnowledgeText, retain []string) error {
	if err := s.EnsureKnowledgeSearch(ctx); err != nil {
		return err
	}
	return s.writeTransaction(func(tx writeRunner) error {
		for _, row := range rows {
			if err := ctx.Err(); err != nil {
				return err
			}
			if _, err := tx.Exec(`INSERT INTO knowledge_search(id,path,title,summary,body,hash,model,vector) VALUES(?,?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET path=excluded.path,title=excluded.title,summary=excluded.summary,body=excluded.body,hash=excluded.hash,model=excluded.model,vector=excluded.vector`, row.ID, row.Path, row.Title, row.Summary, row.Body, row.Hash, row.Model, encodeKnowledgeVector(row.Vector)); err != nil {
				return err
			}
		}
		keep := make(map[string]bool, len(retain))
		for _, id := range retain {
			keep[id] = true
		}
		existing, err := tx.Query(`SELECT id FROM knowledge_search`)
		if err != nil {
			return err
		}
		var remove []string
		for existing.Next() {
			var id string
			if err := existing.Scan(&id); err != nil {
				existing.Close()
				return err
			}
			if !keep[id] {
				remove = append(remove, id)
			}
		}
		err = existing.Err()
		existing.Close()
		if err != nil {
			return err
		}
		for _, id := range remove {
			if _, err := tx.Exec(`DELETE FROM knowledge_search WHERE id=?`, id); err != nil {
				return err
			}
		}
		return nil
	})
}

func encodeKnowledgeVector(vector []float32) []byte {
	if len(vector) == 0 {
		return nil
	}
	raw := make([]byte, len(vector)*4)
	for i, v := range vector {
		binary.LittleEndian.PutUint32(raw[4*i:], math.Float32bits(v))
	}
	return raw
}

func decodeKnowledgeVector(raw []byte) ([]float32, error) {
	if len(raw)%4 != 0 || len(raw) > 65536 {
		return nil, errors.New("invalid stored knowledge vector")
	}
	vector := make([]float32, len(raw)/4)
	for i := range vector {
		v := math.Float32frombits(binary.LittleEndian.Uint32(raw[4*i:]))
		if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
			return nil, errors.New("non-finite knowledge vector")
		}
		vector[i] = v
	}
	return vector, nil
}

func literalFTS(query string) string {
	terms := strings.FieldsFunc(query, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' })
	if len(terms) > 32 {
		terms = terms[:32]
	}
	for i, term := range terms {
		terms[i] = "\"" + strings.ReplaceAll(term, "\"", "\"\"") + "\""
	}
	return strings.Join(terms, " OR ")
}

func (s *Store) SearchKnowledgeText(ctx context.Context, query string, limit int) ([]string, error) {
	if limit < 1 || limit > 200 {
		return nil, errors.New("knowledge search limit must be 1 to 200")
	}
	if err := s.EnsureKnowledgeSearch(ctx); err != nil {
		return nil, err
	}
	query = literalFTS(query)
	if query == "" {
		return []string{}, nil
	}
	rows, err := s.sql().QueryContext(ctx, `SELECT id FROM knowledge_search_fts WHERE knowledge_search_fts MATCH ? ORDER BY bm25(knowledge_search_fts,0,4,2,1),id LIMIT ?`, query, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]string, 0)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

func (s *Store) SearchKnowledgeVectors(ctx context.Context, vector []float32, model string, limit int) ([]string, error) {
	if len(vector) == 0 || limit < 1 || limit > 200 {
		return []string{}, nil
	}
	if err := s.EnsureKnowledgeSearch(ctx); err != nil {
		return nil, err
	}
	rows, err := s.sql().QueryContext(ctx, `SELECT id,vector FROM knowledge_search WHERE model=? AND vector IS NOT NULL ORDER BY id`, model)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type hit struct {
		id    string
		score float64
	}
	hits := make([]hit, 0)
	for rows.Next() {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var id string
		var raw []byte
		if err := rows.Scan(&id, &raw); err != nil {
			return nil, err
		}
		stored, err := decodeKnowledgeVector(raw)
		if err != nil {
			return nil, err
		}
		if len(stored) != len(vector) {
			continue
		}
		score := 0.0
		for i, value := range stored {
			score += float64(value) * float64(vector[i])
		}
		if math.IsNaN(score) || math.IsInf(score, 0) {
			return nil, errors.New("invalid query embedding")
		}
		hits = append(hits, hit{id, score})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].score != hits[j].score {
			return hits[i].score > hits[j].score
		}
		return hits[i].id < hits[j].id
	})
	if len(hits) > limit {
		hits = hits[:limit]
	}
	out := make([]string, 0, len(hits))
	for _, hit := range hits {
		out = append(out, hit.id)
	}
	return out, nil
}

// PurgeKnowledgeConcepts removes derived content as well as canonical metadata.
func (s *Store) PurgeKnowledgeConcepts(ctx context.Context, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	if _, err := s.sql().ExecContext(ctx, `PRAGMA secure_delete=ON`); err != nil {
		return err
	}
	if err := s.EnsureKnowledgeSearch(ctx); err != nil {
		return err
	}
	if _, err := s.sql().ExecContext(ctx, `INSERT INTO knowledge_search_fts(knowledge_search_fts,rank) VALUES('secure-delete',1)`); err != nil {
		return fmt.Errorf("enable private knowledge deletion: %w", err)
	}
	if err := s.writeTransaction(func(tx writeRunner) error {
		for _, id := range ids {
			if _, err := tx.Exec(`DELETE FROM knowledge_search WHERE id=?`, id); err != nil {
				return err
			}
			if _, err := tx.Exec(`DELETE FROM knowledge_documents WHERE concept_id=?`, id); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	var busy, log, checkpointed int
	err := s.db.QueryRowContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &log, &checkpointed)
	if err != nil && err != sql.ErrNoRows {
		return err
	}
	if busy != 0 {
		return errors.New("private deletion committed; WAL purge is blocked by an active reader, retry purge")
	}
	return nil
}
