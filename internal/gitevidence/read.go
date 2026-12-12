package gitevidence

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"

	"github.com/neur0map/prowl/internal/evidence"
)

// ReadRequest selects exact inclusive committed lines. Zero StartLine means 1;
// zero EndLine means EOF. Both zero select the whole blob. Explicit ranges
// outside the file or negative/reversed ranges fail rather than being clamped.
type ReadRequest struct {
	Path               string
	StartLine, EndLine int
}

// ReadResult contains exact raw source bytes, including existing line endings
// and an existing terminal newline. SHA256 hashes Text byte-for-byte. An empty
// whole-file read has the empty-text hash and the range 0,0 (no invented line).
type ReadResult struct {
	Snapshot Snapshot          `json:"snapshot"`
	Source   evidence.Source   `json:"source"`
	Coverage evidence.Coverage `json:"coverage"`
	Text     string            `json:"text"`
}

// Read recovers Search/Compare citations from raw pinned objects, never from
// mutable worktree files, filters, textconv, links or hydrated LFS objects. The
// private raw-blob byte ceiling applies; no partial line or silent truncation
// is returned. Snapshot-only reads remain complete in a shallow repository.
func (r *Repository) Read(ctx context.Context, req ReadRequest) ReadResult {
	ctx, cancel := bounded(ctx)
	defer cancel()
	out := ReadResult{Snapshot: r.snapshot, Coverage: r.coverage(false)}
	out.Coverage.Scope = []string{req.Path}
	if req.StartLine < 0 || req.EndLine < 0 || req.StartLine > 0 && req.EndLine > 0 && req.EndLine < req.StartLine {
		fail(&out.Coverage, ErrInvalid)
		return out
	}
	body, err := r.blob(ctx, req.Path)
	if err != nil {
		fail(&out.Coverage, err)
		return out
	}
	out.Coverage.Scanned = 1
	count := bytes.Count(body, []byte{'\n'})
	if len(body) > 0 && body[len(body)-1] != '\n' {
		count++
	}
	start, end := req.StartLine, req.EndLine
	if start == 0 {
		start = 1
	}
	if end == 0 {
		end = count
	}
	from, to := 0, len(body)
	if count == 0 {
		if req.StartLine != 0 || req.EndLine != 0 {
			fail(&out.Coverage, ErrInvalid)
			return out
		}
		start, end = 0, 0
	} else {
		if start > count || end > count || end < start {
			fail(&out.Coverage, ErrInvalid)
			return out
		}
		line := 1
		for i, b := range body {
			if b != '\n' {
				continue
			}
			if line == end {
				to = i + 1
				break
			}
			line++
			if line == start {
				from = i + 1
			}
		}
		out.Coverage.Matched = end - start + 1
	}
	excerpt := body[from:to]
	sum := sha256.Sum256(excerpt)
	if err := ctx.Err(); err != nil {
		fail(&out.Coverage, err)
		return out
	}
	out.Source = r.source(req.Path, start, end, hex.EncodeToString(sum[:]))
	out.Text = string(excerpt)
	return out
}
