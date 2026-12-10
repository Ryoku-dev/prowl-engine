package cli

import (
	"fmt"

	"github.com/neur0map/prowl/internal/application"
	"github.com/neur0map/prowl/internal/traverse"
	"github.com/spf13/cobra"
)

func withGraphService(command *cobra.Command, run func(*traverse.Service) error) error {
	project, err := application.OpenProject(command.Context(), ".", application.Options{})
	if err != nil {
		return err
	}
	defer project.Close()
	return run(&traverse.Service{Store: project.Store, ReadGuard: project.ReadGuard})
}

func writeBoundedAgentValue(command *cobra.Command, value any, bytes int, reduce func() bool) error {
	if bytes < 0 {
		return fmt.Errorf("response bytes cannot be negative")
	}
	encode, err := contextValueEncoder(command, false)
	if err != nil {
		return err
	}
	for {
		raw, err := encode(value)
		if err != nil {
			return err
		}
		if bytes == 0 || len(raw) <= bytes {
			_, err = command.OutOrStdout().Write(raw)
			return err
		}
		if !reduce() {
			return fmt.Errorf("response budget too small: metadata needs %d bytes", len(raw))
		}
	}
}

func newTraverseCmd() *cobra.Command {
	var request traverse.Request
	var responseBytes int
	command := &cobra.Command{Use: "traverse <path>", Short: "Follow bounded typed static relationships with exact source/target evidence", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		request.Path = args[0]
		return withGraphService(cmd, func(service *traverse.Service) error {
			result, err := service.Traverse(cmd.Context(), request)
			if err != nil {
				return err
			}
			return writeBoundedAgentValue(cmd, &result, responseBytes, func() bool {
				if len(result.Edges) == 0 {
					return false
				}
				result.Edges = result.Edges[:len(result.Edges)-1]
				result.Truncated = true
				result.Limits = appendUnique(result.Limits, "response_bytes")
				keep := map[string]bool{result.Seed: true}
				for _, edge := range result.Edges {
					keep[edge.Source] = true
					keep[edge.Target] = true
				}
				nodes := result.Nodes[:0]
				for _, node := range result.Nodes {
					if keep[node.Path] {
						nodes = append(nodes, node)
					}
				}
				result.Nodes = nodes
				frontier := result.Frontier[:0]
				for _, path := range result.Frontier {
					if keep[path] {
						frontier = append(frontier, path)
					}
				}
				result.Frontier = frontier
				return true
			})
		})
	}}
	command.Flags().StringVar(&request.Direction, "direction", "both", "in, out, or both")
	command.Flags().StringSliceVar(&request.Kinds, "kind", nil, "relationship kinds, comma separated")
	command.Flags().IntVar(&request.Depth, "depth", 1, "maximum graph hops (1 to 4)")
	command.Flags().IntVar(&request.MaxNodes, "max-nodes", 32, "maximum visited files (1 to 256)")
	command.Flags().IntVar(&request.MaxEdges, "max-edges", 64, "maximum relationship rows (1 to 512)")
	command.Flags().BoolVar(&request.OnlyResolved, "only-resolved", false, "omit unresolved relationships; uncertain targets are never followed")
	command.Flags().StringVar(&request.Generation, "generation", "", "require the source generation from an earlier result")
	command.Flags().IntVar(&responseBytes, "response-bytes", 16384, "complete encoded response byte budget (0 disables)")
	return command
}

func newOrientCmd() *cobra.Command {
	var request traverse.OrientRequest
	var responseBytes, maxGroups int
	command := &cobra.Command{Use: "orient", Short: "Map structural communities, boundaries, central files, and cited definitions", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		if maxGroups < 1 || maxGroups > 512 {
			return fmt.Errorf("groups must be 1 to 512")
		}
		return withGraphService(cmd, func(service *traverse.Service) error {
			result, err := service.Orient(cmd.Context(), request)
			if err != nil {
				return err
			}
			if len(result.Groups) > maxGroups {
				result.Groups = result.Groups[:maxGroups]
				result.Partial = true
			}
			if request.Group == "" {
				for i := range result.Groups {
					group := &result.Groups[i]
					if len(group.Members) > 6 {
						group.Members = group.Members[:6]
					}
				}
			}
			return writeBoundedAgentValue(cmd, &result, responseBytes, func() bool {
				if len(result.Groups) == 0 {
					return false
				}
				last := &result.Groups[len(result.Groups)-1]
				if len(last.Symbols) > 0 {
					last.Symbols = last.Symbols[:len(last.Symbols)-1]
				} else if len(last.Members) > 1 {
					last.Members = last.Members[:len(last.Members)-1]
				} else {
					result.Groups = result.Groups[:len(result.Groups)-1]
				}
				result.Partial = true
				return true
			})
		})
	}}
	command.Flags().IntVar(&request.MaxNodes, "max-nodes", 256, "maximum representative graph files (1 to 512)")
	command.Flags().IntVar(&request.MaxEdges, "max-edges", 2048, "maximum sampled relationships (1 to 4096)")
	command.Flags().StringVar(&request.Group, "group", "", "expand one community ID from an earlier orientation")
	command.Flags().StringVar(&request.Generation, "generation", "", "require the source generation from an earlier result")
	command.Flags().IntVar(&maxGroups, "groups", 8, "maximum returned communities")
	command.Flags().IntVar(&responseBytes, "response-bytes", 12288, "complete encoded response byte budget (0 disables)")
	return command
}

func appendUnique(values []string, value string) []string {
	for _, existing := range values {
		if existing == value {
			return values
		}
	}
	return append(values, value)
}
