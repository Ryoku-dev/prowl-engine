package query

import (
	"context"
	"fmt"
	"time"

	"github.com/neur0map/prowl/internal/gitevidence"
)

// SymbolCommit identifies a commit by its full immutable object ID. Date is ISO
// 8601, not a volatile relative age. File disambiguates same-named symbols.
type SymbolCommit struct {
	Commit  string `json:"commit"`
	Author  string `json:"author"`
	Date    string `json:"date"`
	Subject string `json:"subject"`
	File    string `json:"file"`
}

// HistoryResult never conflates unavailable evidence with an empty history.
// Complete is false for Git's merge/rename-limited line walk, even on success.
// Revision pins parser evidence and every traced line to the same commit.
type HistoryResult struct {
	Complete   bool           `json:"complete"`
	Reason     string         `json:"reason"`
	Revision   string         `json:"revision,omitempty"`
	MergeScope string         `json:"merge_scope,omitempty"`
	Commits    []SymbolCommit `json:"commits"`
}

const DefaultHistoryLimit = 10
const historyGitTimeout = 15 * time.Second

// History selects indexed symbols like Definition, then resolves their actual
// ranges with parser evidence at pinned HEAD. Uncommitted edits cannot silently
// change which historical lines are attributed to the symbol. All exact name
// matches are traced, with a bounded aggregate result and one shared deadline.
func (q *Querier) History(ctx context.Context, root, name string, limit int) (HistoryResult, error) {
	out := HistoryResult{Complete: true, Reason: "symbol_not_found", Commits: []SymbolCommit{}}
	if limit <= 0 {
		limit = DefaultHistoryLimit
	}
	if limit > 1000 {
		limit = 1000
	}
	spans, err := q.Span(root, name)
	if err != nil {
		return out, err
	}
	if err := ctx.Err(); err != nil {
		c := gitevidence.CoverageForError(err)
		out.Complete = false
		out.Reason = c.Reason
		return out, nil
	}
	if len(spans) == 0 {
		return out, nil
	}
	targets := spans[:0:0]
	for _, s := range spans {
		if s.Name == name {
			targets = append(targets, s)
		}
	}
	if len(targets) == 0 {
		targets = spans[:1]
	}
	ctx, cancel := context.WithTimeout(ctx, historyGitTimeout)
	defer cancel()
	repo, err := gitevidence.Open(ctx, root, "HEAD")
	if err != nil {
		c := gitevidence.CoverageForError(err)
		out.Complete = c.Complete
		out.Reason = c.Reason
		return out, nil
	}
	out.Revision = repo.Snapshot().Revision
	out.Reason = ""
	out.MergeScope = "git-line-walk"
	seen := make(map[string]bool, len(targets))
	captured := 0
	for i, s := range targets {
		if i >= 100 {
			out.Complete = false
			out.Reason = "limit"
			break
		}
		if s.File == "" || s.LineStart <= 0 || s.LineEnd < s.LineStart {
			out.Complete = false
			out.Reason = "invalid_span"
			continue
		}
		key := fmt.Sprintf("%s:%s", s.File, s.Name)
		if seen[key] {
			continue
		}
		seen[key] = true
		result := repo.History(ctx, gitevidence.HistoryRequest{Path: s.File, Symbol: s.Name, Limit: limit})
		if !result.Coverage.Complete {
			// A later successful line walk must not overwrite a more specific
			// failure (timeout, untracked, shallow, capture/return limit).
			if out.Complete || out.Reason == "line_walk_scope" {
				out.Reason = result.Coverage.Reason
			}
			out.Complete = false
		}
		for _, c := range result.Commits {
			captured += len(c.Commit) + len(c.Author) + len(c.Date) + len(c.Subject) + len(c.File)
			if len(out.Commits) == 1000 || captured > 8<<20 {
				out.Complete = false
				out.Reason = "limit"
				return out, nil
			}
			out.Commits = append(out.Commits, SymbolCommit{Commit: c.Commit, Author: c.Author, Date: c.Date, Subject: c.Subject, File: c.File})
		}
		if ctx.Err() != nil {
			c := gitevidence.CoverageForError(ctx.Err())
			out.Complete = false
			out.Reason = c.Reason
			break
		}
	}
	return out, nil
}
