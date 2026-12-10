// Package traverse exposes bounded static relationships, not runtime call claims.
package traverse

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/neur0map/prowl/internal/store"
)

type Service struct {
	Store     *store.Store
	ReadGuard store.ReadGuard
}
type Request struct {
	Path         string   `json:"path"`
	Direction    string   `json:"direction,omitempty"`
	Kinds        []string `json:"kinds,omitempty"`
	Depth        int      `json:"depth,omitempty"`
	MaxNodes     int      `json:"max_nodes,omitempty"`
	MaxEdges     int      `json:"max_edges,omitempty"`
	OnlyResolved bool     `json:"only_resolved,omitempty"`
	Generation   string   `json:"generation,omitempty"`
}
type Node struct {
	Path  string `json:"path"`
	Depth int    `json:"depth"`
}
type Evidence struct {
	store.Relationship
	Key          string `json:"key"`
	Resolution   string `json:"resolution"`
	Provenance   string `json:"provenance"`
	RawTruncated bool   `json:"raw_truncated,omitempty"`
}
type Result struct {
	Generation string     `json:"generation,omitempty"`
	Seed       string     `json:"seed"`
	Direction  string     `json:"direction"`
	Nodes      []Node     `json:"nodes"`
	Edges      []Evidence `json:"edges"`
	Frontier   []string   `json:"frontier,omitempty"`
	Truncated  bool       `json:"truncated"`
	Limits     []string   `json:"limits,omitempty"`
	Notice     string     `json:"notice"`
}

func Annotate(relation store.Relationship) Evidence {
	keyBytes := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%s\x00%s\x00%s\x00%d\x00%s", relation.Source, relation.Kind, relation.Target, relation.TargetName, relation.Line, relation.Raw)))
	evidence := Evidence{Relationship: relation, Key: hex.EncodeToString(keyBytes[:16]), Resolution: "unresolved", Provenance: "syntax extractor; no target binding proven"}
	if relation.Resolved {
		evidence.Resolution = "resolved-static"
		evidence.Provenance = "syntax extractor and language resolver; not runtime execution proof"
	}
	if relation.Kind == "pkg" {
		evidence.Provenance = "synthetic package dependency; not a proven symbol call"
	}
	if relation.Kind == "cpp_forced" {
		evidence.Provenance = "compiler command context; forced include"
	}
	if len(evidence.Raw) > 256 {
		end := 256
		for end > 0 && !utf8.RuneStart(evidence.Raw[end]) {
			end--
		}
		evidence.Raw = evidence.Raw[:end]
		evidence.RawTruncated = true
	}
	return evidence
}

func (service *Service) Traverse(ctx context.Context, request Request) (Result, error) {
	if request.Depth == 0 {
		request.Depth = 1
	}
	if request.MaxNodes == 0 {
		request.MaxNodes = 32
	}
	if request.MaxEdges == 0 {
		request.MaxEdges = 64
	}
	if request.Direction == "" {
		request.Direction = "both"
	}
	if request.Depth < 1 || request.Depth > 4 || request.MaxNodes < 1 || request.MaxNodes > 256 || request.MaxEdges < 1 || request.MaxEdges > 512 || len(request.Kinds) > 16 {
		return Result{}, fmt.Errorf("graph bounds: depth 1..4, nodes 1..256, edges 1..512, at most 16 kinds")
	}
	if request.Direction != "out" && request.Direction != "in" && request.Direction != "both" {
		return Result{}, fmt.Errorf("graph direction must be in, out, or both")
	}
	path := filepath.ToSlash(filepath.Clean(request.Path))
	if path == "." || path == ".." || strings.HasPrefix(path, "../") || filepath.IsAbs(path) {
		return Result{}, fmt.Errorf("graph seed must be an indexed project-relative file path")
	}
	if service.ReadGuard != nil {
		release, err := service.ReadGuard(ctx)
		if err != nil {
			return Result{}, err
		}
		defer release()
	}
	path, err := service.Store.IndexedPath(ctx, path)
	if err != nil {
		return Result{}, err
	}
	generation, err := service.Store.GetMetaContext(ctx, "reference_generation")
	if err != nil {
		return Result{}, err
	}
	if request.Generation != "" && request.Generation != generation {
		return Result{}, fmt.Errorf("graph generation changed; rerun traversal")
	}
	result := Result{Generation: generation, Seed: path, Direction: request.Direction, Nodes: []Node{{Path: path, Depth: 0}}, Edges: []Evidence{}, Notice: "Static bindings only. Unresolved edges are shown as uncertain and never followed. Synthetic package edges are not symbol calls."}
	seenNodes := map[string]bool{path: true}
	seenEdges := map[int64]bool{}
	limits := map[string]bool{}
	for cursor := 0; cursor < len(result.Nodes); cursor++ {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		node := result.Nodes[cursor]
		if node.Depth == request.Depth {
			result.Frontier = append(result.Frontier, node.Path)
			continue
		}
		remaining := request.MaxEdges - len(result.Edges)
		if remaining == 0 {
			result.Truncated = true
			limits["edges"] = true
			break
		}
		relations, more, err := service.Store.GraphRelationships(ctx, node.Path, request.Direction, request.Kinds, remaining)
		if err != nil {
			return result, err
		}
		if more {
			result.Truncated = true
			limits["edges"] = true
		}
		for _, relation := range relations {
			if seenEdges[relation.ID] {
				continue
			}
			seenEdges[relation.ID] = true
			if request.OnlyResolved && !relation.Resolved {
				continue
			}
			next := relation.Target
			if relation.Source != node.Path {
				next = relation.Source
			}
			if relation.Resolved && next != "" && !seenNodes[next] {
				if len(result.Nodes) == request.MaxNodes {
					result.Truncated = true
					limits["nodes"] = true
					continue
				}
				seenNodes[next] = true
				result.Nodes = append(result.Nodes, Node{Path: next, Depth: node.Depth + 1})
			}
			result.Edges = append(result.Edges, Annotate(relation))
		}
	}
	for _, limit := range []string{"nodes", "edges"} {
		if limits[limit] {
			result.Limits = append(result.Limits, limit)
		}
	}
	return result, nil
}
