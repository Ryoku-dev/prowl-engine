package cli

import (
	"errors"
	"github.com/neur0map/prowl/internal/application"
	"github.com/neur0map/prowl/internal/gitstate"
	"github.com/spf13/cobra"
)

var errGitPreflightBlocked = errors.New("Git preflight blocked; inspect the reported blockers")

func newGitCmd() *cobra.Command {
	command := &cobra.Command{Use: "git", Short: "Inspect exact Git state and preflight host actions without staging, committing, or networking", Args: cobra.NoArgs}
	nativeFlags(command)
	command.AddCommand(newGitStatusCmd(), newGitPreflightCmd())
	for _, operation := range []string{"inspect", "history", "search", "read", "blame", "compare"} {
		command.AddCommand(newGitEvidenceCmd(operation))
	}
	return command
}
func newGitStatusCmd() *cobra.Command {
	var limit, responseBytes int
	var after string
	command := &cobra.Command{Use: "status", Short: "Return a bounded whole-repository index/status snapshot without source indexing", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		if limit < 1 || limit > 1000 {
			return errors.New("--limit must be between 1 and 1000")
		}
		snapshot, err := application.InspectGit(cmd.Context(), ".")
		if err != nil {
			return err
		}
		page, err := snapshot.Page(limit, after)
		if err != nil {
			return err
		}
		return writeBoundedAgentValue(cmd, &page, responseBytes, func() bool {
			if len(page.Paths) < 2 {
				return false
			}
			page.Paths = page.Paths[:len(page.Paths)-1]
			page.Remaining++
			page.NextAfter = page.Paths[len(page.Paths)-1].Path
			return true
		})
	}}
	command.Flags().IntVar(&limit, "limit", 50, "maximum changed paths in this page (1 to 1000; counts and candidate remain complete)")
	command.Flags().StringVar(&after, "after", "", "resume after this literal repository-relative path")
	command.Flags().IntVar(&responseBytes, "response-bytes", 8192, "complete encoded response byte budget")
	return command
}
func newGitPreflightCmd() *cobra.Command {
	var request gitstate.Request
	var responseBytes int
	command := &cobra.Command{Use: "preflight", Short: "Check a fresh exact index or explicit publication source against host-declared scope; never authorizes writes", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		if err := request.Validate(); err != nil {
			return err
		}
		snapshot, err := application.InspectGit(cmd.Context(), ".")
		if err != nil {
			return err
		}
		result, err := gitstate.Check(snapshot, request)
		if err != nil {
			return err
		}
		if err := writeBoundedAgentValue(cmd, &result, responseBytes, func() bool {
			for i := len(result.Blockers) - 1; i >= 0; i-- {
				if len(result.Blockers[i].Paths) > 0 {
					result.Blockers[i].Paths = result.Blockers[i].Paths[:len(result.Blockers[i].Paths)-1]
					return true
				}
			}
			return false
		}); err != nil {
			return err
		}
		if !result.OK {
			cmd.SilenceUsage = true
			return errGitPreflightBlocked
		}
		return nil
	}}
	command.Flags().StringVar(&request.Action, "action", "", "commit or publish; performed only by the host after this check")
	command.Flags().StringVar(&request.Expect, "expect", "", "candidate_id from prowl git status; changed state fails closed")
	command.Flags().StringArrayVar(&request.Owned, "owned", nil, "host-declared literal repository-relative file path; repeat for each commit path (not a glob)")
	command.Flags().StringVar(&request.Source, "source", "", "full current HEAD commit OID for publication")
	command.Flags().StringVar(&request.Remote, "remote", "", "explicit configured remote alias; never contacted")
	command.Flags().StringVar(&request.Target, "target", "", "explicit destination refs/heads/<branch>; no push occurs")
	command.Flags().IntVar(&responseBytes, "response-bytes", 8192, "complete encoded response byte budget")
	return command
}
