package gitevidence

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/neur0map/prowl/internal/parse"
	"github.com/neur0map/prowl/internal/parse/extract"
)

// History walks ancestors of the pinned commit. Pickaxe is literal occurrence
// count (-S), or Git extended-regexp changed-line matching (-G). Merge commits
// are compared to every parent, not silently dropped. Line history follows
// Git's line-walk semantics (including its rename/merge simplification limits).
func (r *Repository) History(ctx context.Context, req HistoryRequest) HistoryResult {
	ctx, cancel := bounded(ctx)
	defer cancel()
	out := HistoryResult{Snapshot: r.snapshot, Coverage: r.coverage(true), Commits: []Commit{}, MergeScope: "all-parent-diffs"}
	out.Coverage.Scope = []string{req.Path}
	n := itemLimit(req.Limit)
	// --diff-merges=separate implies patch output on newer Git. Keep the
	// parent-diff selection for pickaxe, but suppress patches explicitly:
	// parseCommits consumes only the four NUL-delimited metadata fields.
	args := []string{"log", "--no-ext-diff", "--no-textconv", "--no-use-mailmap", "--text", "--no-color", "--no-decorate", "--no-show-signature", "--full-history", "--diff-merges=separate", "--no-patch", "-z", "--format=%H%x00%an%x00%aI%x00%s", "-n", strconv.Itoa(n + 1)}
	lineMode := req.Symbol != "" || req.StartLine != 0 || req.EndLine != 0
	if lineMode && req.Pattern != "" {
		fail(&out.Coverage, ErrInvalid)
		return out
	}
	if strings.IndexByte(req.Pattern, 0) >= 0 || len(req.Pattern) > 16384 {
		fail(&out.Coverage, ErrInvalid)
		return out
	}
	if lineMode {
		start, end, err := r.rangeAt(ctx, req.Path, req.Symbol, req.StartLine, req.EndLine)
		if err != nil {
			fail(&out.Coverage, err)
			return out
		}
		full, err := r.literalPath(req.Path)
		if err != nil {
			fail(&out.Coverage, err)
			return out
		}
		// -L's filename is after the first colon; no quoting or pathspec
		// interpretation is applied to it, even for newline/colon names.
		args = []string{"log", "--no-ext-diff", "--no-textconv", "--no-use-mailmap", "--text", "--no-color", "--no-show-signature", "-z", "--format=%H%x00%an%x00%aI%x00%s", "-n", strconv.Itoa(n + 1), "-s", fmt.Sprintf("-L%d,%d:%s", start, end, full), r.snapshot.Revision}
		out.MergeScope = "git-line-walk"
		// Git's -L does not establish exhaustive merge/rename provenance.
		out.Coverage.Complete = false
		if out.Coverage.Reason == "" {
			out.Coverage.Reason = "line_walk_scope"
		}
	} else {
		if req.Pattern != "" {
			flag := "-S"
			if req.Regex {
				flag = "-G"
			}
			args = append(args, flag+req.Pattern)
		}
		p := req.Path
		if p == "" {
			p = "."
		}
		full, err := r.literalPath(p)
		if err != nil {
			fail(&out.Coverage, err)
			return out
		}
		args = append(args, r.snapshot.Revision, "--", full)
	}
	body, err := r.run(ctx, commandBytes, args...)
	if err != nil {
		fail(&out.Coverage, err)
		return out
	}
	commits, err := parseCommits(body, req.Path)
	if err != nil {
		fail(&out.Coverage, err)
		return out
	}
	if len(commits) > n {
		commits = commits[:n]
		limited(&out.Coverage)
	}
	out.Commits = commits
	out.Coverage.Matched = len(commits)
	if err := ctx.Err(); err != nil {
		fail(&out.Coverage, err)
	}
	return out
}

func parseCommits(body []byte, p string) ([]Commit, error) {
	out := []Commit{}
	seen := map[string]bool{}
	fields := bytes.Split(body, []byte{0})
	if len(fields) > 0 && len(fields[len(fields)-1]) == 0 {
		fields = fields[:len(fields)-1]
	}
	if len(fields)%4 != 0 {
		return nil, ErrUnavailable
	}
	for i := 0; i < len(fields); i += 4 {
		oid := strings.TrimPrefix(string(fields[i]), "\n")
		if !validOID(oid) {
			return nil, ErrUnavailable
		}
		if seen[oid] {
			continue
		}
		seen[oid] = true
		out = append(out, Commit{Commit: oid, Author: string(fields[i+1]), Date: string(fields[i+2]), Subject: string(fields[i+3]), File: p})
	}
	return out, nil
}

func (r *Repository) rangeAt(ctx context.Context, p, name string, start, end int) (int, int, error) {
	body, err := r.blob(ctx, p)
	if err != nil {
		return 0, 0, err
	}
	if name != "" {
		syms, err := r.symbols(ctx, p, body)
		if err != nil {
			return 0, 0, err
		}
		var matches []Symbol
		for _, s := range syms {
			if s.Name == name {
				matches = append(matches, s)
			}
		}
		if len(matches) == 0 {
			return 0, 0, ErrUntracked
		}
		if len(matches) > 1 {
			return 0, 0, ErrAmbiguous
		}
		start, end = matches[0].Source.StartLine, matches[0].Source.EndLine
	}
	lines := bytes.Count(body, []byte{'\n'})
	if len(body) > 0 && body[len(body)-1] != '\n' {
		lines++
	}
	if start <= 0 || end < start || end > lines {
		return 0, 0, ErrInvalid
	}
	return start, end, nil
}

const maxParserBytes = 1 << 20

func (r *Repository) symbols(ctx context.Context, p string, body []byte) ([]Symbol, error) {
	if len(body) > maxParserBytes {
		return nil, ErrOutputLimit
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	head := body
	if len(head) > 512 {
		head = head[:512]
	}
	lang := parse.Detect(p, head)
	if !parse.HasGrammar(lang) {
		return nil, ErrUnsupported
	}
	ex, ok := extract.For(lang)
	if !ok || ex.Lang() != lang {
		return nil, ErrUnsupported
	}
	result, err := ex.Extract(body)
	if err != nil {
		return nil, ErrUnsupported
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(result.Symbols) > maxItems {
		return nil, ErrOutputLimit
	}
	offsets := []int{0}
	for i, b := range body {
		if b == '\n' {
			offsets = append(offsets, i+1)
		}
	}
	out := make([]Symbol, 0, len(result.Symbols))
	textBytes := 0
	for _, s := range result.Symbols {
		if s.StartLine <= 0 || s.EndLine < s.StartLine || s.StartLine > len(offsets) {
			return nil, ErrUnsupported
		}
		end := len(body)
		if s.EndLine < len(offsets) {
			end = offsets[s.EndLine]
		}
		text := body[offsets[s.StartLine-1]:end]
		textBytes += len(text)
		if textBytes > commandBytes {
			return nil, ErrOutputLimit
		}
		sum := sha256.Sum256(text)
		out = append(out, Symbol{Name: s.Name, Kind: s.Kind, Parent: s.Parent, Receiver: s.GoReceiver, Signature: s.Signature,
			Source: r.source(p, s.StartLine, s.EndLine, hex.EncodeToString(sum[:])), Text: string(text)})
	}
	return out, nil
}

// Search matches text in raw blobs of this single pinned historical revision.
// Regex uses Go RE2; default is byte-literal matching. Limits and skip counts
// cover inventory, files read, and returned lines, never only successful hits.
func (r *Repository) Search(ctx context.Context, req SearchRequest) SearchResult {
	ctx, cancel := bounded(ctx)
	defer cancel()
	out := SearchResult{Snapshot: r.snapshot, Coverage: r.coverage(false), Matches: []Match{}}
	out.Coverage.Scope = append([]string(nil), req.Paths...)
	if req.Pattern == "" || len(req.Pattern) > 16384 || strings.IndexByte(req.Pattern, 0) >= 0 {
		fail(&out.Coverage, ErrInvalid)
		return out
	}
	var re *regexp.Regexp
	if req.Regex {
		var err error
		re, err = regexp.Compile(req.Pattern)
		if err != nil {
			fail(&out.Coverage, ErrInvalid)
			return out
		}
	}
	files, more, err := r.files(ctx, req.Paths)
	if err != nil {
		fail(&out.Coverage, err)
		return out
	}
	if more {
		limited(&out.Coverage)
	}
	if len(files) == 0 && len(req.Paths) > 0 {
		fail(&out.Coverage, ErrUntracked)
		return out
	}
	n := itemLimit(req.Limit)
	needle := []byte(req.Pattern)
	consumed := 0
	for _, p := range files {
		body, err := r.blob(ctx, p)
		out.Coverage.Scanned++
		if err != nil {
			out.Coverage.Skipped++
			fail(&out.Coverage, err)
			if ctx.Err() != nil || err == ErrOutputLimit {
				return out
			}
			continue
		}
		consumed += len(body)
		if consumed > commandBytes {
			fail(&out.Coverage, ErrOutputLimit)
			return out
		}
		line := 1
		for len(body) > 0 {
			if line%1024 == 1 {
				if err := ctx.Err(); err != nil {
					fail(&out.Coverage, err)
					return out
				}
			}
			text, rest, found := bytes.Cut(body, []byte{'\n'})
			match := false
			if re != nil {
				match = re.Match(text)
			} else {
				match = bytes.Contains(text, needle)
			}
			if match {
				if len(out.Matches) == n {
					limited(&out.Coverage)
					return out
				}
				rawLine := text
				if found {
					rawLine = body[:len(text)+1]
				}
				sum := sha256.Sum256(rawLine)
				out.Matches = append(out.Matches, Match{Source: r.source(p, line, line, hex.EncodeToString(sum[:])), Text: string(text)})
				out.Coverage.Matched++
			}
			if !found {
				break
			}
			body = rest
			line++
		}
	}
	if err := ctx.Err(); err != nil {
		fail(&out.Coverage, err)
	}
	return out
}

func (r *Repository) files(ctx context.Context, paths []string) ([]string, bool, error) {
	if len(paths) > maxItems {
		return nil, false, ErrInvalid
	}
	args := []string{"ls-tree", "-r", "--name-only", "-z", r.snapshot.Revision, "--"}
	if len(paths) == 0 {
		paths = []string{"."}
	}
	for _, p := range paths {
		full, err := r.literalPath(p)
		if err != nil {
			return nil, false, err
		}
		args = append(args, full)
	}
	body, err := r.run(ctx, commandBytes, args...)
	if err != nil {
		return nil, false, err
	}
	rows := bytes.Split(body, []byte{0})
	out := make([]string, 0, min(maxItems, len(rows)))
	for _, row := range rows {
		if len(row) == 0 {
			continue
		}
		p := string(row)
		if !strings.HasPrefix(p, r.prefix) {
			return nil, false, ErrUnavailable
		}
		if len(out) == maxItems {
			return out, true, nil
		}
		out = append(out, strings.TrimPrefix(p, r.prefix))
	}
	return out, false, nil
}
