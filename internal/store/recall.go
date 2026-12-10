package store

import (
	"context"
	"database/sql"
	"strings"
)

func (s *Store) KnowledgeSearchPaths(ctx context.Context, ids []string) (map[string]string, error) {
	out := make(map[string]string, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	if len(ids) > 200 {
		ids = ids[:200]
	}
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	rows, err := s.sql().QueryContext(ctx, `SELECT id,path FROM knowledge_search WHERE id IN (`+strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")+")", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, path string
		if err := rows.Scan(&id, &path); err != nil {
			return nil, err
		}
		out[id] = path
	}
	return out, rows.Err()
}

func (s *Store) ChunkContaining(path string, line int) (ChunkBody, bool, error) {
	var chunk ChunkBody
	err := s.sql().QueryRow(`SELECT f.rel_path,c.start_line,c.text,c.id FROM chunks c JOIN files f ON f.id=c.file_id WHERE f.rel_path=? AND c.start_line<=? AND c.end_line>=? ORDER BY c.start_line DESC,c.id LIMIT 1`, normalizeRel(path), line, line).Scan(&chunk.File, &chunk.StartLine, &chunk.Text, &chunk.ID)
	if err == sql.ErrNoRows {
		return chunk, false, nil
	}
	return chunk, err == nil, err
}
