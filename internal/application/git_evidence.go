package application

import (
	"context"
	"errors"

	"github.com/neur0map/prowl/internal/gitevidence"
)

// GitRequest selects a fixed, read-only operation on immutable local Git objects.
// Path is relative to start, not the process cwd. Paths selects multiple literal
// scopes for search/compare; it cannot be combined with Path.
type GitRequest struct {
	Operation string   `json:"operation"`
	Ref       string   `json:"ref,omitempty"`
	Base      string   `json:"base,omitempty"`
	Path      string   `json:"path,omitempty"`
	Symbol    string   `json:"symbol,omitempty"`
	Pattern   string   `json:"pattern,omitempty"`
	Paths     []string `json:"paths,omitempty"`
	Regex     bool     `json:"regex,omitempty"`
	Limit     int      `json:"limit,omitempty"`
	StartLine int      `json:"start_line,omitempty"`
	EndLine   int      `json:"end_line,omitempty"`
}

// RunGitEvidence does not open a source index, load models, contact remotes or
// mutate a worktree. An unavailable repository/ref is a typed incomplete result,
// never a successful empty search. Invalid operation selection is an error.
func RunGitEvidence(ctx context.Context, start string, req GitRequest) (any, error) {
	switch req.Operation {
	case "inspect", "history", "search", "read", "blame", "compare":
	default:
		return nil, errors.New("unsupported Git evidence operation")
	}
	if req.Operation == "search" || req.Operation == "compare" {
		if req.Path != "" {
			if len(req.Paths) != 0 {
				return nil, errors.New("use either path or paths, not both")
			}
			req.Paths = []string{req.Path}
		}
	} else if len(req.Paths) != 0 {
		return nil, errors.New("paths is supported only for Git search and compare")
	}
	if req.Operation == "compare" && req.Base == "" {
		return nil, errors.New("Git compare requires a base ref")
	}
	repository, err := gitevidence.Open(ctx, resolveStart(ctx, start), req.Ref)
	if err != nil {
		coverage := gitevidence.CoverageForError(err)
		switch req.Operation {
		case "inspect":
			return gitevidence.Inspection{Coverage: coverage, Branches: []gitevidence.Branch{}, Worktrees: []gitevidence.Worktree{}}, nil
		case "history":
			return gitevidence.HistoryResult{Coverage: coverage, Commits: []gitevidence.Commit{}}, nil
		case "search":
			return gitevidence.SearchResult{Coverage: coverage, Matches: []gitevidence.Match{}}, nil
		case "read":
			return gitevidence.ReadResult{Coverage: coverage}, nil
		case "blame":
			return gitevidence.BlameResult{Coverage: coverage, Lines: []gitevidence.Line{}}, nil
		case "compare":
			return gitevidence.Comparison{Coverage: coverage, Files: []gitevidence.FileChange{}}, nil
		}
	}
	switch req.Operation {
	case "inspect":
		return repository.Inspect(ctx), nil
	case "history":
		return repository.History(ctx, gitevidence.HistoryRequest{Path: req.Path, Symbol: req.Symbol, Pattern: req.Pattern, Regex: req.Regex, Limit: req.Limit, StartLine: req.StartLine, EndLine: req.EndLine}), nil
	case "search":
		return repository.Search(ctx, gitevidence.SearchRequest{Paths: req.Paths, Pattern: req.Pattern, Regex: req.Regex, Limit: req.Limit}), nil
	case "read":
		return repository.Read(ctx, gitevidence.ReadRequest{Path: req.Path, StartLine: req.StartLine, EndLine: req.EndLine}), nil
	case "blame":
		return repository.Blame(ctx, gitevidence.BlameRequest{Path: req.Path, Symbol: req.Symbol, StartLine: req.StartLine, EndLine: req.EndLine}), nil
	case "compare":
		return repository.Compare(ctx, req.Base, req.Paths), nil
	}
	panic("validated Git evidence operation was not dispatched")
}
