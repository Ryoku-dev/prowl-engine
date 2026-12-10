package cli

import (
	"fmt"

	"github.com/neur0map/prowl/internal/application"
	"github.com/neur0map/prowl/internal/learning"
	"github.com/spf13/cobra"
)

func learningEngine(command *cobra.Command) (*learning.Engine, error) {
	ws, err := application.ResolveWorkspace(command.Context(), ".")
	if err != nil {
		return nil, err
	}
	return learning.ForWorkspace(ws)
}

func writeAgentValue(command *cobra.Command, value any) error {
	format, err := resolveFormat(command, command.OutOrStdout())
	if err != nil {
		return err
	}
	text, err := formatValue(value, format)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(command.OutOrStdout(), text)
	return err
}

func newLearnCmd() *cobra.Command {
	command := &cobra.Command{Use: "learn", Short: "Automatically retain scoped observations, lessons, and task handoffs"}
	ingest := &cobra.Command{Use: "ingest", Short: "Ingest bounded JSON or JSONL events from stdin; never executes their commands", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		engine, err := learningEngine(cmd)
		if err != nil {
			return err
		}
		results, err := engine.IngestReader(cmd.Context(), cmd.InOrStdin())
		if err != nil {
			return err
		}
		return writeAgentValue(cmd, results)
	}}
	status := &cobra.Command{Use: "status", Short: "Show automatic-learning scope, configuration, and freshness", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		engine, err := learningEngine(cmd)
		if err != nil {
			return err
		}
		status, err := engine.Status(cmd.Context())
		if err != nil {
			return err
		}
		return writeAgentValue(cmd, status)
	}}
	var limit, responseBytes int
	var stale bool
	var session string
	recall := &cobra.Command{Use: "recall [question]", Short: "Retrieve relevant scoped lessons without dumping session history", RunE: func(cmd *cobra.Command, args []string) error {
		engine, err := learningEngine(cmd)
		if err != nil {
			return err
		}
		records, err := engine.Recall(cmd.Context(), learning.RecallRequest{Query: joinArgs(args), Limit: limit, IncludeStale: stale, Session: session})
		if err != nil {
			return err
		}
		view := learning.Project(records)
		return writeBoundedAgentValue(cmd, &view, responseBytes, view.Reduce)
	}}
	recall.Flags().IntVar(&limit, "limit", 5, "maximum returned observations (1 to 100)")
	recall.Flags().BoolVar(&stale, "include-stale", false, "include explicitly marked stale evidence")
	recall.Flags().StringVar(&session, "session", "", "filter private handoff records to this session")
	recall.Flags().IntVar(&responseBytes, "response-bytes", 8192, "complete encoded memory reply byte budget")
	var handoffLimit, handoffBytes int
	var handoffSession string
	handoff := &cobra.Command{Use: "handoff", Short: "Return a bounded set of current project lessons for task continuation", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		engine, err := learningEngine(cmd)
		if err != nil {
			return err
		}
		records, err := engine.Handoff(cmd.Context(), learning.HandoffRequest{Limit: handoffLimit, Session: handoffSession})
		if err != nil {
			return err
		}
		view := learning.Project(records)
		return writeBoundedAgentValue(cmd, &view, handoffBytes, view.Reduce)
	}}
	handoff.Flags().IntVar(&handoffLimit, "limit", 5, "maximum handoff records")
	handoff.Flags().StringVar(&handoffSession, "session", "", "session identity")
	handoff.Flags().IntVar(&handoffBytes, "response-bytes", 8192, "complete encoded handoff byte budget")
	var all, secrets, yes bool
	var topic string
	forget := &cobra.Command{Use: "forget [id...]", Short: "Permanently purge learned records and their derived search content", RunE: func(cmd *cobra.Command, args []string) error {
		if (all || secrets || topic != "") && !yes {
			return fmt.Errorf("broad deletion requires --yes")
		}
		engine, err := learningEngine(cmd)
		if err != nil {
			return err
		}
		results, err := engine.Forget(cmd.Context(), learning.ForgetRequest{IDs: args, Topic: topic, All: all, Secrets: secrets, Purge: true})
		if err != nil {
			return err
		}
		return writeAgentValue(cmd, results)
	}}
	forget.Flags().BoolVar(&all, "all", false, "forget every learned record in this project")
	forget.Flags().BoolVar(&secrets, "secrets", false, "purge any old record now recognized as secret-shaped")
	forget.Flags().BoolVar(&yes, "yes", false, "confirm broad deletion")
	forget.Flags().StringVar(&topic, "topic", "", "forget matching learned topics")
	consolidate := &cobra.Command{Use: "consolidate", Short: "Prune expired automatic observations; never changes accepted project policy", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		engine, err := learningEngine(cmd)
		if err != nil {
			return err
		}
		results, err := engine.Consolidate(cmd.Context())
		if err != nil {
			return err
		}
		return writeAgentValue(cmd, results)
	}}
	command.AddCommand(ingest, status, recall, handoff, forget, consolidate)
	return command
}
