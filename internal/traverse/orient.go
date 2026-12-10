package traverse

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/neur0map/prowl/internal/store"
)

type OrientRequest struct {
	MaxNodes   int    `json:"max_nodes,omitempty"`
	MaxEdges   int    `json:"max_edges,omitempty"`
	Group      string `json:"group,omitempty"`
	Generation string `json:"generation,omitempty"`
}
type SymbolEvidence struct {
	Name    string `json:"name"`
	Kind    string `json:"kind"`
	File    string `json:"file"`
	Line    int    `json:"line"`
	EndLine int    `json:"end_line"`
}
type Community struct {
	ID            string           `json:"id"`
	Label         string           `json:"label"`
	Summary       string           `json:"summary"`
	Files         int              `json:"files"`
	Languages     map[string]int   `json:"languages"`
	Members       []string         `json:"members"`
	Centers       []string         `json:"centers"`
	Symbols       []SymbolEvidence `json:"symbols,omitempty"`
	InternalEdges int              `json:"internal_edges"`
	BoundaryEdges int              `json:"boundary_edges"`
}
type Orientation struct {
	Generation   string      `json:"generation,omitempty"`
	Method       string      `json:"method"`
	TotalFiles   int         `json:"total_files"`
	SampledFiles int         `json:"sampled_files"`
	SampledEdges int         `json:"sampled_edges"`
	Partial      bool        `json:"partial"`
	Groups       []Community `json:"groups"`
	Notice       string      `json:"notice"`
}
type orientationCache struct {
	Generation string
	MaxNodes   int
	MaxEdges   int
	Result     Orientation
}

func (service *Service) Orient(ctx context.Context, request OrientRequest) (Orientation, error) {
	if request.MaxNodes == 0 {
		request.MaxNodes = 256
	}
	if request.MaxEdges == 0 {
		request.MaxEdges = 2048
	}
	if request.MaxNodes < 1 || request.MaxNodes > 512 || request.MaxEdges < 1 || request.MaxEdges > 4096 {
		return Orientation{}, fmt.Errorf("orientation bounds: nodes 1..512, edges 1..4096")
	}
	if service.ReadGuard != nil {
		release, err := service.ReadGuard(ctx)
		if err != nil {
			return Orientation{}, err
		}
		defer release()
	}
	generation, err := service.Store.GetMetaContext(ctx, "reference_generation")
	if err != nil {
		return Orientation{}, err
	}
	if request.Generation != "" && request.Generation != generation {
		return Orientation{}, fmt.Errorf("orientation generation changed; request a fresh map")
	}
	cacheText, err := service.Store.GetMetaContext(ctx, "orientation_modularity_v1")
	if err != nil {
		return Orientation{}, err
	}
	var cache orientationCache
	if generation != "" && json.Unmarshal([]byte(cacheText), &cache) == nil && cache.Generation == generation && cache.MaxNodes == request.MaxNodes && cache.MaxEdges == request.MaxEdges {
		return selectCommunity(cache.Result, request.Group)
	}
	snapshot, err := service.Store.CommunityGraph(ctx, request.MaxNodes, request.MaxEdges)
	if err != nil {
		return Orientation{}, err
	}
	result := Orientation{Generation: generation, Method: "bounded deterministic modularity local-moving, 8 passes; synthetic package links weighted 1/5", TotalFiles: snapshot.TotalFiles, SampledFiles: len(snapshot.Files), SampledEdges: len(snapshot.Links), Partial: len(snapshot.Files) < snapshot.TotalFiles || snapshot.EdgesTruncated, Groups: []Community{}, Notice: "Structural summaries from indexed files, relationships, and named definitions, not generated architectural claims. A representative sample is not a complete repository map."}
	groups := modularityGroups(snapshot.Files, snapshot.Links)
	membership := map[string]int{}
	byPath := map[string]store.CommunityFile{}
	for _, file := range snapshot.Files {
		byPath[file.Path] = file
	}
	for group, members := range groups {
		for _, path := range members {
			membership[path] = group
		}
	}
	for group, members := range groups {
		sum := sha256.Sum256([]byte(strings.Join(members, "\x00")))
		community := Community{ID: "community:" + hex.EncodeToString(sum[:16]), Label: communityLabel(members), Files: len(members), Languages: map[string]int{}, Members: members}
		for _, path := range members {
			community.Languages[byPath[path].Lang]++
		}
		for _, link := range snapshot.Links {
			left, right := membership[link.Source], membership[link.Target]
			if left == group && right == group {
				community.InternalEdges++
			} else if left == group || right == group {
				community.BoundaryEdges++
			}
		}
		centers := append([]string(nil), members...)
		sort.Slice(centers, func(i, j int) bool {
			if byPath[centers[i]].Degree != byPath[centers[j]].Degree {
				return byPath[centers[i]].Degree > byPath[centers[j]].Degree
			}
			return centers[i] < centers[j]
		})
		if len(centers) > 3 {
			centers = centers[:3]
		}
		community.Centers = centers
		for _, path := range centers {
			symbols, err := service.Store.CommunitySymbols(ctx, path, 3)
			if err != nil {
				return result, err
			}
			for _, symbol := range symbols {
				community.Symbols = append(community.Symbols, SymbolEvidence{Name: symbol.Name, Kind: symbol.Kind, File: symbol.File, Line: symbol.Line, EndLine: symbol.EndLine})
			}
		}
		community.Summary = fmt.Sprintf("%d indexed files, %d internal relationships, %d relationships crossing this sampled community; start at %s.", community.Files, community.InternalEdges, community.BoundaryEdges, strings.Join(centers, ", "))
		result.Groups = append(result.Groups, community)
	}
	if generation != "" {
		encoded, err := json.Marshal(orientationCache{Generation: generation, MaxNodes: request.MaxNodes, MaxEdges: request.MaxEdges, Result: result})
		if err != nil {
			return result, err
		}
		if err := service.Store.SetMetaContext(ctx, "orientation_modularity_v1", string(encoded)); err != nil {
			return result, err
		}
	}
	return selectCommunity(result, request.Group)
}

func selectCommunity(result Orientation, id string) (Orientation, error) {
	if id == "" {
		return result, nil
	}
	for _, group := range result.Groups {
		if group.ID == id {
			result.Groups = []Community{group}
			return result, nil
		}
	}
	return Orientation{}, fmt.Errorf("community not found in this source generation; rerun orient")
}
func communityLabel(members []string) string {
	if len(members) == 1 {
		return members[0]
	}
	prefix := strings.Split(filepath.ToSlash(filepath.Dir(members[0])), "/")
	for _, path := range members[1:] {
		parts := strings.Split(filepath.ToSlash(filepath.Dir(path)), "/")
		common := 0
		for common < len(prefix) && common < len(parts) && prefix[common] == parts[common] {
			common++
		}
		prefix = prefix[:common]
	}
	if len(prefix) == 0 || len(prefix) == 1 && prefix[0] == "." {
		return "cross-directory community"
	}
	return strings.Join(prefix, "/")
}
