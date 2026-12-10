package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

type Relationship struct {
	ID         int64  `json:"-"`
	Source     string `json:"source"`
	Target     string `json:"target,omitempty"`
	Kind       string `json:"kind"`
	Line       int    `json:"line,omitempty"`
	TargetLine int    `json:"target_line,omitempty"`
	TargetName string `json:"target_name,omitempty"`
	TargetType string `json:"target_type,omitempty"`
	Resolved   bool   `json:"resolved"`
	Raw        string `json:"raw,omitempty"`
}

func (s *Store) GraphRelationships(ctx context.Context, path, direction string, kinds []string, limit int) ([]Relationship, bool, error) {
	if limit < 1 || limit > 513 || len(kinds) > 16 {
		return nil, false, errors.New("invalid graph relationship bounds")
	}
	var fileID int64
	if err := s.sql().QueryRowContext(ctx, `SELECT id FROM files WHERE rel_path=?`, normalizeRel(path)).Scan(&fileID); err != nil {
		return nil, false, err
	}
	forward := `e.file_id=?`
	reverse := `((e.dst_type='file' AND e.dst_id=?) OR (e.dst_type='symbol' AND e.dst_id IN (SELECT id FROM symbols WHERE file_id=?)) OR (e.dst_type='resource' AND e.dst_id IN (SELECT id FROM resources WHERE file_id=?)))`
	var predicate string
	var args []any
	switch direction {
	case "out":
		predicate = forward
		args = []any{fileID}
	case "in":
		predicate = reverse
		args = []any{fileID, fileID, fileID}
	case "both":
		predicate = "(" + forward + " OR " + reverse + ")"
		args = []any{fileID, fileID, fileID, fileID}
	default:
		return nil, false, fmt.Errorf("graph direction must be in, out, or both")
	}
	clause, kindArgs := inClause("e.kind", kinds)
	args = append(args, kindArgs...)
	args = append(args, limit+1)
	rows, err := s.sql().QueryContext(ctx, `SELECT e.id,origin.rel_path,COALESCE(target_file.rel_path,symbol_file.rel_path,resource_file.rel_path,''),e.kind,IFNULL(e.line,0),COALESCE(target_symbol.start_line,target_resource.line,0),COALESCE(target_symbol.name,target_resource.name,''),IFNULL(e.dst_type,''),e.resolved,IFNULL(e.raw,'') FROM edges e JOIN files origin ON origin.id=e.file_id LEFT JOIN files target_file ON e.dst_type='file' AND target_file.id=e.dst_id LEFT JOIN symbols target_symbol ON e.dst_type='symbol' AND target_symbol.id=e.dst_id LEFT JOIN files symbol_file ON symbol_file.id=target_symbol.file_id LEFT JOIN resources target_resource ON e.dst_type='resource' AND target_resource.id=e.dst_id LEFT JOIN files resource_file ON resource_file.id=target_resource.file_id WHERE `+predicate+clause+` ORDER BY origin.rel_path,e.line,e.kind,e.raw,e.id LIMIT ?`, args...)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	out := make([]Relationship, 0, limit)
	for rows.Next() {
		var relation Relationship
		if err := rows.Scan(&relation.ID, &relation.Source, &relation.Target, &relation.Kind, &relation.Line, &relation.TargetLine, &relation.TargetName, &relation.TargetType, &relation.Resolved, &relation.Raw); err != nil {
			return nil, false, err
		}
		if len(out) == limit {
			return out, true, nil
		}
		out = append(out, relation)
	}
	return out, false, rows.Err()
}

func (s *Store) IndexedPath(ctx context.Context, path string) (string, error) {
	var normalized string
	err := s.sql().QueryRowContext(ctx, `SELECT rel_path FROM files WHERE rel_path=?`, normalizeRel(path)).Scan(&normalized)
	if err == sql.ErrNoRows {
		return "", fmt.Errorf("path %q is not indexed", path)
	}
	return normalized, err
}
