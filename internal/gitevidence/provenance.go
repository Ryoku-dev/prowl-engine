package gitevidence

import (
	"bytes"
	"context"
	"strconv"
	"strings"
)

// Blame attributes committed lines, not worktree edits, ownership or authority.
// It never applies textconv or follows uncommitted/filtered worktree contents.
func (r *Repository) Blame(ctx context.Context, req BlameRequest) BlameResult {
	ctx, cancel := bounded(ctx)
	defer cancel()
	out := BlameResult{Snapshot: r.snapshot, Coverage: r.coverage(true), Lines: []Line{}}
	out.Coverage.Scope = []string{req.Path}
	start, end, err := r.rangeAt(ctx, req.Path, req.Symbol, req.StartLine, req.EndLine)
	if err != nil {
		fail(&out.Coverage, err)
		return out
	}
	if end-start+1 > maxItems {
		fail(&out.Coverage, ErrOutputLimit)
		return out
	}
	out.Source = r.source(req.Path, start, end, "")
	full, err := r.literalPath(req.Path)
	if err != nil {
		fail(&out.Coverage, err)
		return out
	}
	body, err := r.run(ctx, commandBytes, "blame", "--line-porcelain", "--no-textconv", "-l", "-L", strconv.Itoa(start)+","+strconv.Itoa(end), r.snapshot.Revision, "--", full)
	if err != nil {
		fail(&out.Coverage, err)
		return out
	}
	lines, err := parseBlame(body)
	if err != nil {
		fail(&out.Coverage, err)
		return out
	}
	if len(lines) != end-start+1 {
		fail(&out.Coverage, ErrUnavailable)
		return out
	}
	out.Lines = lines
	out.Coverage.Scanned = len(lines)
	out.Coverage.Matched = len(lines)
	if err := ctx.Err(); err != nil {
		fail(&out.Coverage, err)
	}
	return out
}

func parseBlame(body []byte) ([]Line, error) {
	out := []Line{}
	var current Line
	active := false
	for len(body) > 0 {
		row, rest, _ := bytes.Cut(body, []byte{'\n'})
		body = rest
		if !active {
			fields := strings.Fields(string(row))
			if len(fields) < 3 || len(fields) > 4 || !validOID(fields[0]) {
				return nil, ErrUnavailable
			}
			original, e1 := strconv.Atoi(fields[1])
			final, e2 := strconv.Atoi(fields[2])
			if e1 != nil || e2 != nil || original <= 0 || final <= 0 {
				return nil, ErrUnavailable
			}
			current = Line{Revision: fields[0], OriginalLine: original, FinalLine: final}
			active = true
			continue
		}
		switch {
		case bytes.HasPrefix(row, []byte("author ")):
			current.Author = string(row[len("author "):])
		case bytes.Equal(row, []byte("boundary")):
			current.Boundary = true
		case bytes.HasPrefix(row, []byte("filename ")):
			p := string(row[len("filename "):])
			if strings.HasPrefix(p, "\"") {
				var err error
				p, err = strconv.Unquote(p)
				if err != nil {
					return nil, ErrUnavailable
				}
			}
			current.OriginalPath = p
		case len(row) > 0 && row[0] == '\t':
			if current.OriginalPath == "" {
				return nil, ErrUnavailable
			}
			current.Text = string(row[1:])
			out = append(out, current)
			active = false
		}
	}
	if active {
		return nil, ErrUnavailable
	}
	return out, nil
}

// Inspect reads branch OIDs and Git's registered worktree metadata only. This
// is a bounded point-in-time inventory, not an atomic snapshot of mutable refs.
// No other worktree's files are opened and no branch is checked out.
func (r *Repository) Inspect(ctx context.Context) Inspection {
	ctx, cancel := bounded(ctx)
	defer cancel()
	out := Inspection{Snapshot: r.snapshot, Coverage: r.coverage(false), Branches: []Branch{}, Worktrees: []Worktree{}}
	out.Coverage.Scope = []string{"refs/heads", "refs/remotes", "registered-worktrees"}
	body, err := r.run(ctx, metadataBytes, "for-each-ref", "--count="+strconv.Itoa(maxItems+1), "--sort=refname", "--format=%(refname)%00%(objectname)", "refs/heads/", "refs/remotes/")
	if err != nil {
		fail(&out.Coverage, err)
		return out
	}
	for _, row := range bytes.Split(body, []byte{'\n'}) {
		if len(row) == 0 {
			continue
		}
		name, oid, ok := bytes.Cut(row, []byte{0})
		if !ok || !validOID(string(oid)) {
			fail(&out.Coverage, ErrUnavailable)
			return out
		}
		if len(out.Branches) == maxItems {
			limited(&out.Coverage)
			break
		}
		out.Branches = append(out.Branches, Branch{Name: string(name), Revision: string(oid)})
	}
	body, err = r.run(ctx, metadataBytes, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		fail(&out.Coverage, err)
		return out
	}
	var w Worktree
	for _, field := range bytes.Split(body, []byte{0}) {
		if len(field) == 0 {
			if w.Path != "" {
				if len(out.Worktrees) == maxItems {
					limited(&out.Coverage)
					break
				}
				out.Worktrees = append(out.Worktrees, w)
				w = Worktree{}
			}
			continue
		}
		key, value, _ := strings.Cut(string(field), " ")
		switch key {
		case "worktree":
			w.Path = value
		case "HEAD":
			if !validOID(value) {
				fail(&out.Coverage, ErrUnavailable)
				return out
			}
			w.Revision = value
		case "branch":
			w.Branch = value
		case "bare":
			w.Bare = true
		case "detached":
			w.Detached = true
		case "locked":
			w.Locked = value
			if value == "" {
				w.Locked = "locked"
			}
		case "prunable":
			w.Prunable = value
			if value == "" {
				w.Prunable = "prunable"
			}
		}
	}
	out.Coverage.Scanned = len(out.Branches) + len(out.Worktrees)
	out.Coverage.Matched = out.Coverage.Scanned
	if err := ctx.Err(); err != nil {
		fail(&out.Coverage, err)
	}
	return out
}
