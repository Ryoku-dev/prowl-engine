package gitstate

import (
	"bytes"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

func parseStatus(data []byte) (Snapshot, error) {
	s := Snapshot{Schema: Schema, Paths: []Entry{}, Operations: []string{}, Remotes: []string{}}
	if !utf8.Valid(data) || len(data) == 0 || data[len(data)-1] != 0 {
		return s, fmt.Errorf("invalid porcelain-v2 status encoding")
	}
	seen := map[string]Entry{}
	for _, raw := range bytes.Split(data[:len(data)-1], []byte{0}) {
		line := string(raw)
		if strings.HasPrefix(line, "# ") {
			key, value, ok := strings.Cut(line[2:], " ")
			if !ok {
				return s, fmt.Errorf("invalid status header")
			}
			switch key {
			case "branch.oid":
				if value == "(initial)" {
					s.Unborn = true
				} else if validOID(value) {
					s.Head = value
				} else {
					return s, fmt.Errorf("invalid HEAD object identity")
				}
			case "branch.head":
				if value == "(detached)" {
					s.Detached = true
				} else {
					s.Branch = value
				}
			case "branch.upstream":
				if s.Upstream == nil {
					s.Upstream = &Upstream{Freshness: "local tracking ref only; remote not checked"}
				}
				s.Upstream.Ref = value
			case "branch.ab":
				fields := strings.Fields(value)
				if len(fields) != 2 || !strings.HasPrefix(fields[0], "+") || !strings.HasPrefix(fields[1], "-") {
					return s, fmt.Errorf("invalid ahead/behind counts")
				}
				ahead, e1 := strconv.Atoi(fields[0][1:])
				behind, e2 := strconv.Atoi(fields[1][1:])
				if e1 != nil || e2 != nil || ahead < 0 || behind < 0 {
					return s, fmt.Errorf("invalid ahead/behind counts")
				}
				if s.Upstream == nil {
					s.Upstream = &Upstream{Freshness: "local tracking ref only; remote not checked"}
				}
				s.Upstream.Ahead = &ahead
				s.Upstream.Behind = &behind
			}
			continue
		}
		var e Entry
		switch {
		case strings.HasPrefix(line, "? "):
			e = Entry{Path: line[2:], Index: "?", Worktree: "?", Untracked: true}
		case strings.HasPrefix(line, "1 "):
			f := strings.SplitN(line, " ", 9)
			if len(f) != 9 || len(f[1]) != 2 || len(f[2]) != 4 || !validOID(f[6]) || !validOID(f[7]) {
				return s, fmt.Errorf("invalid tracked status record")
			}
			e = Entry{Path: f[8], Index: f[1][:1], Worktree: f[1][1:], Submodule: f[2], HeadOID: f[6], IndexOID: f[7], IndexMode: f[4], Staged: f[1][0] != '.', Unstaged: f[1][1] != '.'}
		case strings.HasPrefix(line, "u "):
			f := strings.SplitN(line, " ", 11)
			if len(f) != 11 || len(f[1]) != 2 {
				return s, fmt.Errorf("invalid conflict record")
			}
			e = Entry{Path: f[10], Index: f[1][:1], Worktree: f[1][1:], Submodule: f[2], Conflict: true}
		default:
			return s, fmt.Errorf("unsupported porcelain-v2 record")
		}
		if !validPath(e.Path) {
			return s, fmt.Errorf("invalid Git path")
		}
		if old, ok := seen[e.Path]; ok {
			switch {
			case e.Untracked && old.Index == "D" && !old.Untracked:
				old.Untracked = true
				e = old
			case old.Untracked && e.Index == "D" && !e.Untracked:
				e.Untracked = true
			default:
				return s, fmt.Errorf("duplicate Git status record")
			}
		} else if len(seen) >= maxPaths {
			return s, fmt.Errorf("Git changed-path limit exceeds %d", maxPaths)
		}
		seen[e.Path] = e
	}
	for _, e := range seen {
		s.Paths = append(s.Paths, e)
		s.Counts.Changed++
		if e.Staged {
			s.Counts.Staged++
		}
		if e.Unstaged {
			s.Counts.Unstaged++
		}
		if e.Untracked {
			s.Counts.Untracked++
		}
		if e.Conflict {
			s.Counts.Conflicts++
		}
		if e.Staged && e.Unstaged {
			s.Counts.Partial++
		}
	}
	if !s.Unborn && s.Head == "" {
		return s, fmt.Errorf("missing HEAD identity")
	}
	if !s.Detached && s.Branch == "" {
		return s, fmt.Errorf("missing branch identity")
	}
	sort.Slice(s.Paths, func(i, j int) bool { return s.Paths[i].Path < s.Paths[j].Path })
	return s, nil
}

func validateIndex(data []byte) error {
	if len(data) == 0 {
		return nil
	}
	if data[len(data)-1] != 0 {
		return fmt.Errorf("unterminated index metadata")
	}
	for _, row := range bytes.Split(data[:len(data)-1], []byte{0}) {
		meta, p, ok := bytes.Cut(row, []byte{'\t'})
		f := strings.Split(string(meta), " ")
		if !ok || len(f) != 3 || len(f[0]) != 6 || !validOID(f[1]) || len(f[2]) != 1 || f[2][0] < '0' || f[2][0] > '3' || !validPath(string(p)) {
			return fmt.Errorf("invalid index entry")
		}
	}
	return nil
}
