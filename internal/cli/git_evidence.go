package cli

import (
	"github.com/neur0map/prowl/internal/application"
	"github.com/spf13/cobra"
)

func newGitEvidenceCmd(operation string) *cobra.Command {
	request := application.GitRequest{Operation: operation}
	var short string
	switch operation {
	case "inspect":
		short = "Inspect local branch OIDs and registered worktrees without reading other worktree source"
	case "history":
		short = "Walk pinned ancestors, literal pickaxe changes, or explicitly scoped line/symbol history"
	case "search":
		short = "Search raw source at one immutable revision, not every historical revision"
	case "read":
		short = "Recover exact committed lines and their citation hash from a pinned revision"
	case "blame":
		short = "Read pinned line or symbol provenance; attribution does not establish ownership"
	case "compare":
		short = "Compare parser-cited symbol definitions at two immutable revisions"
	}
	command := &cobra.Command{Use: operation, Short: short, Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		result, err := application.RunGitEvidence(nativeContext(cmd), ".", request)
		if err != nil {
			return err
		}
		return writeNative(cmd, result)
	}}
	command.Flags().StringVar(&request.Ref, "ref", "HEAD", "local commit/ref to resolve once; never fetches")
	switch operation {
	case "search", "compare":
		command.Flags().StringArrayVar(&request.Paths, "path", nil, "literal path relative to the request root; repeat for multiple scopes")
	case "history", "read", "blame":
		command.Flags().StringVar(&request.Path, "path", "", "literal path relative to the request root")
	}
	switch operation {
	case "history", "blame":
		command.Flags().StringVar(&request.Symbol, "symbol", "", "unique exact parser symbol name at the pinned revision")
	}
	switch operation {
	case "history", "search":
		command.Flags().StringVar(&request.Pattern, "pattern", "", "literal text; history matches occurrence-count changes, search matches pinned blob lines")
		command.Flags().BoolVar(&request.Regex, "regex", false, "history: Git extended-regexp changed lines; search: Go RE2 matching")
		command.Flags().IntVar(&request.Limit, "limit", 10, "maximum returned commits or matches (up to 1000; coverage reports limits)")
	}
	switch operation {
	case "history", "read", "blame":
		command.Flags().IntVar(&request.StartLine, "start-line", 0, "inclusive first line; history/blame require a range or symbol")
		command.Flags().IntVar(&request.EndLine, "end-line", 0, "inclusive last line; read defaults to EOF")
	}
	if operation == "compare" {
		command.Flags().StringVar(&request.Base, "base", "", "required local base commit/ref, resolved once")
	}
	return command
}
