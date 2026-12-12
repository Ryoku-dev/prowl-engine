package gitevidence

import (
	"bytes"
	"context"
	"errors"
	"strings"
)

// Compare compares baseRef to this repository's pinned head, using raw blobs
// and parser definitions on each side. Renames are explicit deletion/addition,
// not a similarity guess; overload ambiguity and unsupported files stay visible.
// paths is literal and relative to the root passed to Open.
func (r *Repository) Compare(ctx context.Context, baseRef string, paths []string) Comparison {
	ctx, cancel := bounded(ctx)
	defer cancel()
	out := Comparison{Head: r.snapshot, Coverage: r.coverage(false), Files: []FileChange{}}
	out.Coverage.Scope = append([]string(nil), paths...)
	base, err := Open(ctx, r.snapshot.Root, baseRef)
	if err != nil {
		fail(&out.Coverage, err)
		return out
	}
	base.prefix = r.prefix
	out.Base = base.snapshot
	if len(paths) > maxItems {
		fail(&out.Coverage, ErrInvalid)
		return out
	}
	args := []string{"diff", "--no-ext-diff", "--no-textconv", "--no-renames", "--ignore-submodules=none", "--name-status", "-z", base.snapshot.Revision, r.snapshot.Revision, "--"}
	if len(paths) == 0 {
		paths = []string{"."}
	}
	for _, p := range paths {
		full, err := r.literalPath(p)
		if err != nil {
			fail(&out.Coverage, err)
			return out
		}
		args = append(args, full)
	}
	body, err := r.run(ctx, commandBytes, args...)
	if err != nil {
		fail(&out.Coverage, err)
		return out
	}
	fields := bytes.Split(body, []byte{0})
	if len(fields) > 0 && len(fields[len(fields)-1]) == 0 {
		fields = fields[:len(fields)-1]
	}
	if len(fields)%2 != 0 {
		fail(&out.Coverage, ErrUnavailable)
		return out
	}
	consumed := 0
	for i := 0; i < len(fields); i += 2 {
		if len(out.Files) == maxItems {
			limited(&out.Coverage)
			return out
		}
		status, full := string(fields[i]), string(fields[i+1])
		if !strings.HasPrefix(full, r.prefix) || (status != "A" && status != "D" && status != "M" && status != "T") {
			fail(&out.Coverage, ErrUnavailable)
			return out
		}
		p := strings.TrimPrefix(full, r.prefix)
		file := FileChange{Path: p, Status: status, Symbols: []SymbolChange{}}
		out.Coverage.Scanned++
		var before, after []Symbol
		if status != "A" {
			before, err = base.fileSymbols(ctx, p, &consumed)
		}
		if err == nil && status != "D" {
			after, err = r.fileSymbols(ctx, p, &consumed)
		}
		if err != nil {
			file.Reason = CoverageForError(err).Reason
			out.Coverage.Skipped++
			fail(&out.Coverage, err)
			out.Files = append(out.Files, file)
			if ctx.Err() != nil || errors.Is(err, ErrOutputLimit) {
				return out
			}
			err = nil
			continue
		}
		changes, err := compareSymbols(before, after)
		if err != nil {
			file.Reason = CoverageForError(err).Reason
			out.Coverage.Skipped++
			fail(&out.Coverage, err)
		} else {
			file.Symbols = changes
		}
		out.Files = append(out.Files, file)
		out.Coverage.Matched += len(changes)
	}
	if err := ctx.Err(); err != nil {
		fail(&out.Coverage, err)
	}
	return out
}

func (r *Repository) fileSymbols(ctx context.Context, p string, consumed *int) ([]Symbol, error) {
	body, err := r.blob(ctx, p)
	if err != nil {
		return nil, err
	}
	*consumed += len(body)
	if *consumed > commandBytes {
		return nil, ErrOutputLimit
	}
	symbols, err := r.symbols(ctx, p, body)
	if err != nil {
		return nil, err
	}
	for _, s := range symbols {
		*consumed += len(s.Text)
		if *consumed > commandBytes {
			return nil, ErrOutputLimit
		}
	}
	return symbols, nil
}

func symbolKey(s Symbol) string {
	return s.Kind + "\x00" + s.Parent + "\x00" + s.Receiver + "\x00" + s.Name
}
func compareSymbols(before, after []Symbol) ([]SymbolChange, error) {
	old := make(map[string]int, len(before))
	newer := make(map[string]int, len(after))
	for i, s := range before {
		k := symbolKey(s)
		if _, ok := old[k]; ok {
			return nil, ErrAmbiguous
		}
		old[k] = i
	}
	for i, s := range after {
		k := symbolKey(s)
		if _, ok := newer[k]; ok {
			return nil, ErrAmbiguous
		}
		newer[k] = i
	}
	out := []SymbolChange{}
	for i, s := range before {
		j, ok := newer[symbolKey(s)]
		if !ok {
			out = append(out, SymbolChange{Kind: "removed", Before: &before[i]})
			continue
		}
		if s.Source.SHA256 != after[j].Source.SHA256 || s.Signature != after[j].Signature {
			out = append(out, SymbolChange{Kind: "modified", Before: &before[i], After: &after[j]})
		}
	}
	for i, s := range after {
		if _, ok := old[symbolKey(s)]; !ok {
			out = append(out, SymbolChange{Kind: "added", After: &after[i]})
		}
	}
	return out, nil
}
