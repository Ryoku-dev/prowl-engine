package traverse

import (
	"math"
	"sort"

	"github.com/neur0map/prowl/internal/store"
)

// modularityGroups performs the local-moving phase of modularity optimization.
// It is bounded to eight deterministic passes, not a claim of optimal clustering.
func modularityGroups(files []store.CommunityFile, links []store.CommunityLink) [][]string {
	paths := make([]string, len(files))
	for i, file := range files {
		paths[i] = file.Path
	}
	sort.Strings(paths)
	index := make(map[string]int, len(paths))
	for i, path := range paths {
		index[path] = i
	}
	adjacency := make([]map[int]float64, len(paths))
	degree := make([]float64, len(paths))
	labels := make([]int, len(paths))
	totals := make([]float64, len(paths))
	for i := range adjacency {
		adjacency[i] = map[int]float64{}
		labels[i] = i
	}
	for _, link := range links {
		left, leftOK := index[link.Source]
		right, rightOK := index[link.Target]
		if !leftOK || !rightOK || left == right {
			continue
		}
		weight := 5.0
		if link.Kind == "pkg" {
			weight = 1.0
		}
		adjacency[left][right] += weight
		adjacency[right][left] += weight
		degree[left] += weight
		degree[right] += weight
	}
	volume := 0.0
	for i, value := range degree {
		totals[i] = value
		volume += value
	}
	if volume > 0 {
		for pass := 0; pass < 8; pass++ {
			changed := false
			for node := range paths {
				if degree[node] == 0 {
					continue
				}
				old := labels[node]
				totals[old] -= degree[node]
				weights := map[int]float64{}
				for neighbor, weight := range adjacency[node] {
					weights[labels[neighbor]] += weight
				}
				best := old
				bestGain := weights[old] - degree[node]*totals[old]/volume
				candidates := make([]int, 0, len(weights))
				for label := range weights {
					candidates = append(candidates, label)
				}
				sort.Ints(candidates)
				for _, label := range candidates {
					gain := weights[label] - degree[node]*totals[label]/volume
					if gain > bestGain+1e-12 || math.Abs(gain-bestGain) <= 1e-12 && best != old && label < best {
						best, bestGain = label, gain
					}
				}
				labels[node] = best
				totals[best] += degree[node]
				if best != old {
					changed = true
				}
			}
			if !changed {
				break
			}
		}
	}
	groups := map[int][]string{}
	for node, path := range paths {
		groups[labels[node]] = append(groups[labels[node]], path)
	}
	out := make([][]string, 0, len(groups))
	for _, members := range groups {
		out = append(out, members)
	}
	sort.Slice(out, func(i, j int) bool {
		if len(out[i]) != len(out[j]) {
			return len(out[i]) > len(out[j])
		}
		return out[i][0] < out[j][0]
	})
	return out
}
