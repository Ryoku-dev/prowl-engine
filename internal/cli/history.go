package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/neur0map/prowl/internal/query"
)

// newHistoryCmd reports the commits that touched a symbol -- the "why is this
// code the way it is" lookup that, in practice, is answered with raw `git log
// -L` by hand. It resolves the symbol's CURRENT line range from the index and
// asks git for the commits over that range, newest first. Like def, span, and
// peek it needs the workspace root (to run git there), so it is not built from
// the generic helper. A --limit caps how many commits a symbol returns so a
// long-lived one does not flood the context.
func newHistoryCmd() *cobra.Command {
	var limit int
	c := &cobra.Command{
		Use:   "history <name-or-id>",
		Short: "Commits that touched a symbol: why the code is the way it is",
		Long: "Commits that touched a symbol at pinned HEAD, newest first: full object ID, author, ISO date, and subject.\n\n" +
			"Parser evidence resolves the symbol at that revision, rather than applying uncommitted line numbers.\n" +
			"Completeness and reason are always returned: Git's line walk has merge/rename scope limitations,\n" +
			"and unavailable, untracked, shallow, cancelled, and bounded results are not authoritative empty history.\n" +
			"When a name matches several symbols, each commit is tagged with its file.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, a []string) error {
			format, err := resolveFormat(cmd, cmd.OutOrStdout())
			if err != nil {
				return err
			}
			q, ws, s, closer, err := openQuerier(cmd.Context(), false)
			if err != nil {
				return err
			}
			defer closer()
			result, err := q.History(cmd.Context(), ws.Root, a[0], limit)
			if err != nil {
				return err
			}
			if !result.Complete {
				fmt.Fprintf(cmd.ErrOrStderr(), "note: incomplete history for %q (%s)\n", a[0], result.Reason)
			} else if len(result.Commits) == 0 {
				fmt.Fprintf(cmd.ErrOrStderr(), "hint: no commit history for %q (%s)\n", a[0], result.Reason)
			}
			if files := distinctFiles(result.Commits); len(files) > 1 {
				fmt.Fprintf(cmd.ErrOrStderr(), "note: %q matches %d symbols (%v); history for each is shown, tagged by file\n", a[0], len(files), files)
			}
			_ = s.RecordAnswer(result)
			str, err := formatValue(result, format)
			if err != nil {
				return err
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), str)
			return err
		},
	}
	c.Flags().IntVar(&limit, "limit", 0, fmt.Sprintf("cap commits per symbol to N (0 = default %d)", query.DefaultHistoryLimit))
	return c
}

// distinctFiles lists, in first-seen order, the files a history result spans, so
// an ambiguous name's separate symbols can be named in a single hint.
func distinctFiles(commits []query.SymbolCommit) []string {
	seen := make(map[string]bool, len(commits))
	var files []string
	for _, c := range commits {
		if !seen[c.File] {
			seen[c.File] = true
			files = append(files, c.File)
		}
	}
	return files
}
