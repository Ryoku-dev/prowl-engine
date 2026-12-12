package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"

	"github.com/neur0map/prowl/internal/application"
	"github.com/neur0map/prowl/internal/research"
	"github.com/spf13/cobra"
)

func nativeFlags(cmd *cobra.Command) {
	cmd.PersistentFlags().Int("response-bytes", 64<<10, "maximum encoded reply bytes (1 to 1048576)")
	cmd.PersistentFlags().String("session", "", "exact session (defaults to PROWL_SESSION_ID)")
}
func nativeContext(cmd *cobra.Command) context.Context { return commandSession(cmd) }
func writeNative(cmd *cobra.Command, value any) error {
	n := brainResponseBytes(cmd)
	if n < 1 || n > 1<<20 {
		return errors.New("--response-bytes must be between 1 and 1048576")
	}
	return writeBoundedAgentValue(cmd, value, n, func() bool { return false })
}

func newWebCmd() *cobra.Command {
	group := &cobra.Command{Use: "web", Short: "Read a URL or query an explicit search provider; results are untrusted"}
	nativeFlags(group)
	group.PersistentFlags().Bool("no-retain", false, "read without a project or temporary evidence store")
	group.PersistentFlags().Bool("allow-private", false, "permit local or private destinations for this request")
	fetch := researchCommand("fetch URL", "Read an HTTP(S) document and return a recoverable text window", cobra.ExactArgs(1))
	fetch.Flags().Int("limit", 0, "preview bytes (default up to 8192)")
	search := researchCommand("search QUERY", "Send a public query to one explicitly selected provider", cobra.ExactArgs(1))
	search.Flags().String("provider", "", "brave (PROWL_BRAVE_API_KEY) or searxng")
	search.Flags().String("endpoint", "", "SearXNG /search URL")
	search.Flags().Int("limit", 10, "maximum search results")
	group.AddCommand(fetch, search)
	return group
}

func newResearchCmd() *cobra.Command {
	group := &cobra.Command{Use: "research", Short: "Recall, recover and forget scoped temporary external evidence"}
	nativeFlags(group)
	recall := researchCommand("recall QUERY", "Search retained text in this workspace and session only", cobra.ExactArgs(1))
	list := researchCommand("list", "List recent external evidence metadata", cobra.NoArgs)
	for _, c := range []*cobra.Command{recall, list} {
		c.Flags().Int("limit", 10, "maximum records (1 to 100)")
	}
	show := researchCommand("show ID", "Inspect metadata or recover exact bytes with the representation hash", cobra.ExactArgs(1))
	show.Flags().String("hash", "", "full representation SHA-256")
	show.Flags().String("representation", "", "text (default) or raw")
	show.Flags().Int("offset", 0, "zero-based byte offset")
	show.Flags().Int("limit", 0, "maximum bytes recovered")
	ingest := researchCommand("ingest", "Read a JSON array of host search results from stdin", cobra.NoArgs)
	ingest.Flags().String("provider", "", "name of the host search provider")
	confirm := researchCommand("corroborate ID", "Record a provisional lesson backed by a positive observation and current local anchors", cobra.ExactArgs(1))
	confirm.Flags().String("summary", "", "observed correspondence, not policy")
	confirm.Flags().String("evidence", "", "JSON object with kind, observation and hashed anchors")
	group.AddCommand(recall, list, show, ingest, confirm, newCaptureCmd(),
		researchCommand("forget ID...", "Purge selected records and linked descendants and block replay", cobra.MinimumNArgs(1)),
		researchCommand("clear", "Clear the exact scope and invalidate pending captures", cobra.NoArgs),
		researchCommand("maintain", "Reclaim expired records and finish pending lesson purges", cobra.NoArgs))
	return group
}

func researchCommand(use, short string, args cobra.PositionalArgs) *cobra.Command {
	return &cobra.Command{Use: use, Short: short, Args: args, RunE: func(cmd *cobra.Command, values []string) error {
		req := application.ResearchRequest{Operation: cmd.Name(), ResponseBytes: brainResponseBytes(cmd)}
		if req.ResponseBytes <= 0 || req.ResponseBytes > 1<<20 {
			return research.ErrBudget
		}
		flags := cmd.Flags()
		if flags.Lookup("limit") != nil {
			req.Limit, _ = flags.GetInt("limit")
		}
		if cmd.Parent().Name() == "web" {
			req.AllowPrivate, _ = flags.GetBool("allow-private")
			req.NoRetain, _ = flags.GetBool("no-retain")
		}
		switch req.Operation {
		case "fetch":
			req.URL = values[0]
		case "search":
			req.Query = values[0]
			req.Provider, _ = flags.GetString("provider")
			req.Endpoint, _ = flags.GetString("endpoint")
		case "ingest":
			req.Provider, _ = flags.GetString("provider")
			data, err := io.ReadAll(io.LimitReader(cmd.InOrStdin(), captureMax+1))
			if err != nil || len(data) > captureMax || decodeFrame(data, &req.Results) != nil || req.Results == nil {
				return research.ErrInvalid
			}
		case "recall":
			req.Query = values[0]
		case "show":
			req.ID = values[0]
			req.Hash, _ = flags.GetString("hash")
			req.Representation, _ = flags.GetString("representation")
			req.Offset, _ = flags.GetInt("offset")
		case "forget":
			req.IDs = values
		case "corroborate":
			req.ID = values[0]
			req.Summary, _ = flags.GetString("summary")
			raw, _ := flags.GetString("evidence")
			if decodeFrame([]byte(raw), &req.Evidence) != nil {
				return research.ErrInvalid
			}
		}
		out, err := application.RunResearch(nativeContext(cmd), ".", req)
		if err != nil {
			return err
		}
		return writeNative(cmd, out)
	}}
}

func decodeFrame(raw []byte, out any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(out) != nil || dec.Decode(new(any)) != io.EOF {
		return research.ErrInvalid
	}
	return nil
}
