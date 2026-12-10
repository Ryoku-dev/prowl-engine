package store

import "strings"

// IndexedSource reconstructs bounded indexed chunks without reading the workspace.
// Missing lines are blank because the indexer omits whitespace-only chunks.
func (s *Store) IndexedSource(path string) (string, bool, error) {
	rows, err := s.sql().Query(`SELECT c.start_line,c.end_line,c.text FROM chunks c JOIN files f ON f.id=c.file_id WHERE f.rel_path=? ORDER BY c.start_line`, normalizeRel(path))
	if err != nil {
		return "", false, err
	}
	defer rows.Close()
	const maxBytes = 4 << 20
	const maxLines = 100000
	var b strings.Builder
	next, count := 1, 0
	for rows.Next() {
		var start, end int
		var text string
		if err := rows.Scan(&start, &end, &text); err != nil {
			return "", false, err
		}
		if start < next || end < start || end > maxLines || strings.Count(text, "\n") != end-start || b.Len()+start-next+len(text)+1 > maxBytes {
			return "", false, nil
		}
		if count > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(strings.Repeat("\n", start-next))
		b.WriteString(text)
		next = end + 1
		count++
	}
	if err := rows.Err(); err != nil {
		return "", false, err
	}
	return b.String(), count > 0, nil
}
