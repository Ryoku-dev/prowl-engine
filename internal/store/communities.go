package store

import (
	"context"
	"strings"
)

type CommunityFile struct {
	Path   string `json:"path"`
	Lang   string `json:"language"`
	Role   string `json:"role,omitempty"`
	Degree int    `json:"degree"`
}
type CommunityLink struct {
	Source string
	Target string
	Kind   string
	Line   int
}
type CommunitySnapshot struct {
	TotalFiles     int
	Files          []CommunityFile
	Links          []CommunityLink
	EdgesTruncated bool
}

const communityLinksSQL = `SELECT e.file_id AS source_id,CASE e.dst_type WHEN 'file' THEN e.dst_id WHEN 'symbol' THEN sy.file_id WHEN 'resource' THEN r.file_id END AS target_id,e.kind,IFNULL(e.line,0) AS line FROM edges e LEFT JOIN symbols sy ON e.dst_type='symbol' AND sy.id=e.dst_id LEFT JOIN resources r ON e.dst_type='resource' AND r.id=e.dst_id WHERE e.resolved=1`

func (s *Store) CommunityGraph(ctx context.Context, maxNodes, maxEdges int) (CommunitySnapshot, error) {
	var snapshot CommunitySnapshot
	if err := s.sql().QueryRowContext(ctx, `SELECT COUNT(*) FROM files`).Scan(&snapshot.TotalFiles); err != nil {
		return snapshot, err
	}
	rows, err := s.sql().QueryContext(ctx, `WITH links AS MATERIALIZED (`+communityLinksSQL+`),degree AS (SELECT id,COUNT(*) AS n FROM (SELECT source_id AS id FROM links UNION ALL SELECT target_id AS id FROM links WHERE target_id IS NOT NULL) GROUP BY id) SELECT f.rel_path,f.lang,IFNULL(f.role,''),IFNULL(degree.n,0) FROM files f LEFT JOIN degree ON degree.id=f.id ORDER BY IFNULL(degree.n,0) DESC,f.rel_path LIMIT ?`, maxNodes)
	if err != nil {
		return snapshot, err
	}
	for rows.Next() {
		var file CommunityFile
		if err := rows.Scan(&file.Path, &file.Lang, &file.Role, &file.Degree); err != nil {
			rows.Close()
			return snapshot, err
		}
		snapshot.Files = append(snapshot.Files, file)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return snapshot, err
	}
	if len(snapshot.Files) == 0 {
		return snapshot, nil
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(snapshot.Files)), ",")
	args := make([]any, 0, 2*len(snapshot.Files)+1)
	for repeat := 0; repeat < 2; repeat++ {
		for _, file := range snapshot.Files {
			args = append(args, file.Path)
		}
	}
	args = append(args, maxEdges+1)
	rows, err = s.sql().QueryContext(ctx, `WITH links AS (`+communityLinksSQL+`) SELECT source.rel_path,target.rel_path,links.kind,links.line FROM links JOIN files source ON source.id=links.source_id JOIN files target ON target.id=links.target_id WHERE source.rel_path IN (`+placeholders+`) AND target.rel_path IN (`+placeholders+`) AND source.id<>target.id ORDER BY source.rel_path,target.rel_path,links.kind,links.line LIMIT ?`, args...)
	if err != nil {
		return snapshot, err
	}
	defer rows.Close()
	for rows.Next() {
		var link CommunityLink
		if err := rows.Scan(&link.Source, &link.Target, &link.Kind, &link.Line); err != nil {
			return snapshot, err
		}
		if len(snapshot.Links) == maxEdges {
			snapshot.EdgesTruncated = true
			break
		}
		snapshot.Links = append(snapshot.Links, link)
	}
	return snapshot, rows.Err()
}

func (s *Store) CommunitySymbols(ctx context.Context, path string, limit int) ([]SymbolHit, error) {
	rows, err := s.sql().QueryContext(ctx, `SELECT sy.id,sy.name,sy.kind,IFNULL(sy.signature,''),f.rel_path,sy.start_line,sy.end_line FROM symbols sy JOIN files f ON f.id=sy.file_id WHERE f.rel_path=? ORDER BY CASE sy.kind WHEN 'type' THEN 0 WHEN 'class' THEN 0 WHEN 'function' THEN 1 ELSE 2 END,sy.start_line,sy.name LIMIT ?`, path, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SymbolHit
	for rows.Next() {
		var hit SymbolHit
		if err := rows.Scan(&hit.ID, &hit.Name, &hit.Kind, &hit.Signature, &hit.File, &hit.Line, &hit.EndLine); err != nil {
			return nil, err
		}
		out = append(out, hit)
	}
	return out, rows.Err()
}
