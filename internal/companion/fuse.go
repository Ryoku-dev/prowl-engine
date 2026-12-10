package companion

import (
	"math"
	"sort"
)

// DefaultFusionK is the reciprocal-rank-fusion constant from Cormack, Clarke
// and Buettcher (SIGIR 2009); it damps the influence of top ranks so one list
// cannot dominate.
const DefaultFusionK = 60

// Fused is one fused result.
type Fused struct {
	ID    string  `json:"id"`
	Score float64 `json:"score"`
	// Ranks holds the 1-based rank of ID in each input list, 0 when absent.
	Ranks []int `json:"ranks"`
}

// Fuse merges ranked ID lists (best first) with reciprocal rank fusion:
// score(id) = sum over lists of 1/(k + rank). It needs no score calibration
// between models, which is why a code model and a prose model can be combined
// directly. k <= 0 uses DefaultFusionK. A duplicate ID within one list counts
// at its best rank. Ties break by best single rank, then ID, so output is
// deterministic.
func Fuse(k int, lists ...[]string) []Fused {
	if k <= 0 {
		k = DefaultFusionK
	}
	index := map[string]int{}
	var out []Fused
	for li, list := range lists {
		for r, id := range list {
			i, ok := index[id]
			if !ok {
				i = len(out)
				index[id] = i
				out = append(out, Fused{ID: id, Ranks: make([]int, len(lists))})
			}
			if out[i].Ranks[li] == 0 {
				out[i].Ranks[li] = r + 1
				out[i].Score += 1 / float64(k+r+1)
			}
		}
	}
	sort.Slice(out, func(a, b int) bool {
		if out[a].Score != out[b].Score {
			return out[a].Score > out[b].Score
		}
		if ba, bb := bestRank(out[a].Ranks), bestRank(out[b].Ranks); ba != bb {
			return ba < bb
		}
		return out[a].ID < out[b].ID
	})
	return out
}

func bestRank(ranks []int) int {
	best := math.MaxInt
	for _, r := range ranks {
		if r > 0 && r < best {
			best = r
		}
	}
	return best
}

// Rank orders docs by cosine similarity to query, best first, returning doc
// indexes. Ties break by index. Zero vectors score 0. It is the exact ranking
// the evaluation uses, exported so recall over prose memory ranks the same way.
func Rank(query []float32, docs [][]float32) []int {
	scores := make([]float64, len(docs))
	qn := norm(query)
	for i, d := range docs {
		scores[i] = cosine(query, qn, d)
	}
	order := make([]int, len(docs))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool { return scores[order[a]] > scores[order[b]] })
	return order
}

func norm(v []float32) float64 {
	var s float64
	for _, x := range v {
		s += float64(x) * float64(x)
	}
	return math.Sqrt(s)
}

func cosine(q []float32, qn float64, d []float32) float64 {
	if len(q) != len(d) || qn == 0 {
		return 0
	}
	var dot, dn float64
	for i := range q {
		dot += float64(q[i]) * float64(d[i])
		dn += float64(d[i]) * float64(d[i])
	}
	if dn == 0 {
		return 0
	}
	return dot / (qn * math.Sqrt(dn))
}
