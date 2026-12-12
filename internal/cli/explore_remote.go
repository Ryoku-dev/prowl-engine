package cli

import (
	"errors"
	"os"

	"github.com/neur0map/prowl/internal/application"
	"github.com/spf13/cobra"
)

func addRemoteExploreCommands(parent *cobra.Command) {
	for _, operation := range []string{"open", "tree", "find", "read", "search", "refs", "log", "index"} {
		parent.AddCommand(newRemoteExploreCommand(operation))
	}
}

func newRemoteExploreCommand(operation string) *cobra.Command {
	request := application.ExploreRequest{Operation: operation}
	var paths []string
	var authorize bool
	command := &cobra.Command{
		Use:   operation + " URL",
		Short: remoteExploreDescription(operation),
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			request.URL = args[0]
			if operation == "read" || operation == "index" {
				request.Paths = paths
			} else {
				if len(paths) > 1 {
					return errors.New("this operation accepts at most one --path")
				}
				if len(paths) == 1 {
					request.Path = paths[0]
				}
			}
			request.Authorization = ""
			if authorize {
				request.Authorization = os.Getenv("PROWL_GIT_AUTHORIZATION")
				if request.Authorization == "" {
					return errors.New("--authorize requires an explicit PROWL_GIT_AUTHORIZATION header")
				}
			}
			result, err := application.ExploreRemote(nativeContext(cmd), ".", request)
			if result != nil {
				if writeErr := writeNative(cmd, result); writeErr != nil {
					return writeErr
				}
			}
			return err
		},
	}
	flags := command.Flags()
	flags.StringVar(&request.Ref, "ref", "HEAD", "Git ref or immutable full commit ID")
	flags.StringVar(&request.Transport, "transport", "https", "explicit transport: https, ssh, or local")
	flags.StringArrayVar(&paths, "path", nil, "repository-relative path (repeat for read/index)")
	flags.BoolVar(&request.NoRetain, "no-retain", false, "use ephemeral objects without retained evidence or portable continuations")
	flags.BoolVar(&authorize, "authorize", false, "explicitly use PROWL_GIT_AUTHORIZATION for the exact HTTPS origin")
	flags.Int64Var(&request.MaxWireBytes, "max-wire-bytes", 0, "Git wire byte cap (0 uses the bounded default)")
	switch operation {
	case "tree", "find", "search", "refs", "log":
		flags.IntVar(&request.Limit, "limit", 0, "maximum page results (0 uses the bounded default)")
		flags.StringVar(&request.Next, "next", "", "scope-bound continuation; preserve the immutable --ref and query")
	case "read":
		flags.StringVar(&request.Next, "next", "", "scope-bound continuation; preserve the immutable --ref and paths")
	}
	switch operation {
	case "tree":
		flags.BoolVar(&request.Recursive, "recursive", false, "list nested tree entries")
	case "find":
		flags.StringVar(&request.Pattern, "pattern", "*", "Go path.Match pattern (not recursive ** glob)")
	case "search":
		flags.StringVar(&request.Query, "query", "", "explicit text to scan in complete fetched blobs")
		flags.BoolVar(&request.Regex, "regex", false, "interpret query as a RE2 regular expression")
		flags.BoolVar(&request.IgnoreCase, "ignore-case", false, "case-insensitive matching")
	case "refs":
		flags.StringVar(&request.Prefix, "prefix", "", "explicit ref-name prefix")
	case "read":
		flags.IntVar(&request.StartLine, "start-line", 0, "first one-based line to return (whole blob is fetched)")
		flags.IntVar(&request.EndLine, "end-line", 0, "last inclusive line to return")
		flags.StringVar(&request.Hash, "hash", "", "expected whole-blob SHA-256 for exact recovery")
	case "index":
		flags.IntVar(&request.Limit, "limit", 512, "maximum source chunks to embed (1 to 4096, 5-second compute cap)")
		flags.BoolVar(&request.Full, "full", false, "explicitly materialize the entire bounded snapshot")
		flags.StringVar(&request.Question, "question", "", "question for cited scratch-index context")
		flags.IntVar(&request.BudgetTokens, "budget-tokens", 1800, "estimated token budget for context")
	}
	return command
}

func remoteExploreDescription(operation string) string {
	switch operation {
	case "open":
		return "Resolve an immutable Git snapshot without a checkout"
	case "tree":
		return "List pinned repository entries without fetching file content"
	case "find":
		return "Find pinned paths by filename pattern"
	case "read":
		return "Read exact pinned source ranges; whole blobs are fetched"
	case "search":
		return "Download bounded pinned blobs and scan locally"
	case "refs":
		return "List remote refs with exact object IDs"
	case "log":
		return "Inspect the pinned commit graph"
	default:
		return "Explicitly index selected paths or a full remote snapshot in scratch state"
	}
}
