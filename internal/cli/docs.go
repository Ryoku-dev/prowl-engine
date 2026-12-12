package cli

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/neur0map/prowl/internal/application"
	"github.com/neur0map/prowl/internal/docs"
	"github.com/neur0map/prowl/internal/netpolicy"
)

func newDocsCmd() *cobra.Command {
	command := &cobra.Command{
		Use:   "docs",
		Short: "Crawl and search external documentation",
		Long: "Ingest documentation sites (or local Markdown trees) into a shared, " +
			"indexed corpus and search it with the same bounded, cited retrieval used for code.",
	}
	nativeFlags(command)
	command.AddCommand(newDocsAddCmd(), newDocsListCmd(), newDocsRemoveCmd(), newDocsSearchCmd())
	return command
}

func newDocsAddCmd() *cobra.Command {
	var name string
	var depth, maxPages, maxRequests, maxFrontier, maxSitemaps int
	var maxBytes int64
	var maxDuration time.Duration
	var selectors []string
	var rate float64
	var local, noLLMS, allowPartial, allowPrivate bool
	command := &cobra.Command{
		Use:   "add <url-or-path>",
		Short: "Crawl a docs site or ingest a local Markdown tree",
		Args:  cobra.ExactArgs(1),
		RunE: func(command *cobra.Command, args []string) error {
			ctx := nativeContext(command)
			home, err := docs.Home()
			if err != nil {
				return err
			}
			target := args[0]
			isURL := strings.HasPrefix(target, "http://") || strings.HasPrefix(target, "https://")
			if isURL && !local {
				u, err := url.Parse(target)
				if err != nil {
					return fmt.Errorf("invalid URL: %w", err)
				}
				cfg := docs.CrawlConfig{
					MaxDepth: depth, MaxPages: maxPages, Rate: rate, SamePathPrefix: true, NoLLMS: noLLMS,
					MaxRequests: maxRequests, MaxFrontier: maxFrontier, MaxBytes: maxBytes,
					MaxDuration: maxDuration, MaxSitemaps: maxSitemaps, Selectors: selectors,
					AllowPartial: allowPartial, Policy: netpolicy.Policy{AllowPrivate: allowPrivate},
					Progress: func(pages, quarantined int, _ string) {
						if pages%10 == 0 && pages > 0 {
							fmt.Fprintf(command.ErrOrStderr(), "\rcrawled %d pages (%d quarantined)...", pages, quarantined)
						}
					},
				}
				res, err := docs.AddRemote(ctx, home, name, u, cfg)
				if err != nil {
					return err
				}
				fmt.Fprintf(command.ErrOrStderr(), "\r")
				return writeDocsAdd(command, res)
			}
			target, err = application.ResolvePath(ctx, target)
			if err != nil {
				return err
			}
			res, err := docs.AddLocal(ctx, home, name, target)
			if err != nil {
				return err
			}
			return writeDocsAdd(command, res)
		},
	}
	command.Flags().StringVar(&name, "name", "", "source name (default: host or directory name)")
	command.Flags().IntVar(&depth, "depth", 3, "maximum crawl depth (remote only)")
	command.Flags().IntVar(&maxPages, "max-pages", 200, "maximum pages to crawl (remote only)")
	command.Flags().Float64Var(&rate, "rate", 5, "requests per second (remote only)")
	command.Flags().BoolVar(&local, "local", false, "treat the argument as a local directory")
	command.Flags().BoolVar(&noLLMS, "no-llms", false, "skip the llms.txt / llms-full.txt fast path (remote only)")
	command.Flags().IntVar(&maxRequests, "max-requests", 664, "maximum HTTP requests including discovery and redirects (remote only)")
	command.Flags().IntVar(&maxFrontier, "max-frontier", 4096, "maximum unique discovered resource identities (remote only)")
	command.Flags().Int64Var(&maxBytes, "max-bytes", 64<<20, "maximum shared received and cached body bytes (remote only)")
	command.Flags().DurationVar(&maxDuration, "max-duration", 2*time.Minute, "total refresh deadline including publication (remote only)")
	command.Flags().IntVar(&maxSitemaps, "max-sitemaps", 32, "maximum sitemap resources (remote only)")
	command.Flags().StringArrayVar(&selectors, "selector", nil, "preferred content selector, repeat in priority order (remote only)")
	command.Flags().BoolVar(&allowPartial, "allow-partial", false, "publish usable pages after scope or budget exhaustion with incomplete coverage (remote only)")
	command.Flags().BoolVar(&allowPrivate, "allow-private", false, "explicitly allow local/private network addresses; credential endpoints remain denied (remote only)")
	return command
}

func writeDocsAdd(command *cobra.Command, result docs.AddResult) error {
	return writeNative(command, struct {
		Source   docs.Source     `json:"source"`
		Indexed  int             `json:"indexed"`
		Coverage docs.CrawlStats `json:"coverage"`
	}{Source: result.Source, Indexed: result.Indexed, Coverage: result.Coverage})
}

func newDocsListCmd() *cobra.Command {
	var asJSON bool
	command := &cobra.Command{
		Use:   "list",
		Short: "List ingested documentation sources",
		Args:  cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			home, err := docs.Home()
			if err != nil {
				return err
			}
			m, err := docs.LoadManifest(home)
			if err != nil {
				return err
			}
			out := command.OutOrStdout()
			if asJSON {
				return json.NewEncoder(out).Encode(m.Sources)
			}
			if len(m.Sources) == 0 {
				fmt.Fprintln(out, "No documentation sources. Add one with `prowl docs add <url>`.")
				return nil
			}
			for _, s := range m.Sources {
				origin := s.URL
				if origin == "" {
					origin = s.Path
				}
				fmt.Fprintf(out, "%-24s %d pages  %s\n", s.Name, s.Pages, origin)
			}
			return nil
		},
	}
	command.Flags().BoolVar(&asJSON, "json", false, "output JSON")
	return command
}

func newDocsRemoveCmd() *cobra.Command {
	command := &cobra.Command{
		Use:   "remove <name>",
		Short: "Remove an ingested documentation source",
		Args:  cobra.ExactArgs(1),
		RunE: func(command *cobra.Command, args []string) error {
			home, err := docs.Home()
			if err != nil {
				return err
			}
			src, err := docs.Remove(command.Context(), home, args[0])
			if err != nil {
				return err
			}
			fmt.Fprintf(command.OutOrStdout(), "Removed docs source %q (%d pages)\n", src.Name, src.Pages)
			return nil
		},
	}
	return command
}

func newDocsSearchCmd() *cobra.Command {
	var budgetTokens int
	var asJSON bool
	command := &cobra.Command{
		Use:   "search <question>",
		Short: "Retrieve bounded context from ingested documentation",
		Args:  cobra.ExactArgs(1),
		RunE: func(command *cobra.Command, args []string) error {
			home, err := docs.Home()
			if err != nil {
				return err
			}
			packet, err := docs.Search(home, args[0], budgetTokens)
			if err != nil {
				return err
			}
			return writeContextPacket(command, packet, asJSON)
		},
	}
	command.Flags().IntVar(&budgetTokens, "budget-tokens", 1800, "estimated token budget")
	command.Flags().BoolVar(&asJSON, "json", false, "output JSON")
	return command
}
