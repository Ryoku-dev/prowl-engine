package cli

import (
	"fmt"
	"time"

	"github.com/neur0map/prowl/internal/application"
	"github.com/neur0map/prowl/internal/artifact"
	"github.com/neur0map/prowl/internal/store"
	"github.com/spf13/cobra"
)

func withArtifactEngine(command *cobra.Command, run func(*artifact.Engine) error) error {
	ws, err := application.ResolveWorkspace(command.Context(), ".")
	if err != nil {
		return err
	}
	database, err := store.OpenContext(command.Context(), ws.DB)
	if err != nil {
		return err
	}
	defer database.Close()
	engine, err := artifact.ForWorkspace(command.Context(), database, ws)
	if err != nil {
		return err
	}
	return run(engine)
}

func newArtifactsCmd() *cobra.Command {
	command := &cobra.Command{Use: "artifacts", Short: "Retain, search, and recover bounded tool output without rerunning commands"}
	var title string
	var days, maxItems, maxBytes int
	ingest := &cobra.Command{Use: "ingest", Short: "Retain stdin as a private, redacted, expiring output and return a recoverable preview", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		if days < 1 || days > 365 {
			return fmt.Errorf("retention days must be 1 to 365")
		}
		return withArtifactEngine(cmd, func(engine *artifact.Engine) error {
			engine.Retention = time.Duration(days) * 24 * time.Hour
			engine.MaxItems = maxItems
			engine.MaxBytes = maxBytes
			view, err := engine.Ingest(cmd.Context(), title, cmd.InOrStdin())
			if err != nil {
				return err
			}
			return writeAgentValue(cmd, view)
		})
	}}
	ingest.Flags().StringVar(&title, "title", "tool output", "short source label; no command is executed")
	ingest.Flags().IntVar(&days, "days", 7, "retention in days (1 to 365)")
	ingest.Flags().IntVar(&maxItems, "max-items", 1000, "maximum retained outputs in this project")
	ingest.Flags().IntVar(&maxBytes, "max-bytes", 64<<20, "maximum retained text bytes in this project")
	var offset, bytes int
	get := &cobra.Command{Use: "get <handle>", Short: "Recover an exact retained UTF-8 byte window; expired or foreign handles are rejected", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		return withArtifactEngine(cmd, func(engine *artifact.Engine) error {
			view, err := engine.Get(cmd.Context(), args[0], offset, bytes)
			if err != nil {
				return err
			}
			return writeAgentValue(cmd, view)
		})
	}}
	get.Flags().IntVar(&offset, "offset", 0, "UTF-8 byte offset from the beginning of retained text")
	get.Flags().IntVar(&bytes, "bytes", 4096, "maximum retained text bytes in this window (1 to 65536)")
	var limit int
	search := &cobra.Command{Use: "search <question>", Short: "Search retained output locally instead of reading or rerunning whole logs", Args: cobra.MinimumNArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		return withArtifactEngine(cmd, func(engine *artifact.Engine) error {
			views, err := engine.Search(cmd.Context(), joinArgs(args), limit)
			if err != nil {
				return err
			}
			return writeAgentValue(cmd, views)
		})
	}}
	search.Flags().IntVar(&limit, "limit", 5, "maximum matched output previews (1 to 50)")
	var all, yes bool
	prune := &cobra.Command{Use: "prune", Short: "Purge expired output and its search data; --all deletes all project output", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		if all && !yes {
			return fmt.Errorf("deleting all retained output requires --yes")
		}
		return withArtifactEngine(cmd, func(engine *artifact.Engine) error {
			count, err := engine.Prune(cmd.Context(), all)
			if err != nil {
				return err
			}
			return writeAgentValue(cmd, map[string]int64{"purged": count})
		})
	}}
	prune.Flags().BoolVar(&all, "all", false, "delete all retained output in this project")
	prune.Flags().BoolVar(&yes, "yes", false, "confirm broad deletion")
	command.AddCommand(ingest, get, search, prune)
	return command
}
