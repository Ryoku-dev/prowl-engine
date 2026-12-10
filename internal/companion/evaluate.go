package companion

import (
	"context"
	"fmt"
	"math"
	"runtime"
	"sort"
	"strings"
	"time"
	"unicode"
)

type Metrics struct {
	Queries   int     `json:"queries"`
	RecallAt1 float64 `json:"recall_at_1"`
	RecallAt5 float64 `json:"recall_at_5"`
	MRR       float64 `json:"mrr"`
}
type ModelMeasurement struct {
	Info           Info  `json:"model"`
	WallLoadNS     int64 `json:"wall_load_ns"`
	HeapDeltaBytes int64 `json:"heap_delta_bytes"`
	QueryMedianNS  int64 `json:"query_median_ns"`
	QueryP95NS     int64 `json:"query_p95_ns"`
	CPUTimeNS      int64 `json:"cpu_time_ns,omitempty"`
}
type EvaluationRun struct {
	Strategy string             `json:"strategy"`
	Models   []string           `json:"models,omitempty"`
	Overall  Metrics            `json:"overall"`
	ByKind   map[string]Metrics `json:"by_kind"`
}
type Evaluation struct {
	Corpus    string             `json:"corpus"`
	Digest    string             `json:"corpus_sha256"`
	Documents int                `json:"documents"`
	Queries   int                `json:"queries"`
	Models    []ModelMeasurement `json:"models"`
	Runs      []EvaluationRun    `json:"runs"`
	Caveat    string             `json:"caveat"`
}

func words(text string) []string {
	return strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
}
func lexicalRank(corpus Corpus, query Query) []string {
	terms := words(query.Text)
	type hit struct {
		id    string
		score float64
	}
	hits := make([]hit, 0, len(corpus.Docs))
	for _, doc := range corpus.Docs {
		counts := map[string]int{}
		tokens := words(doc.Text)
		for _, word := range tokens {
			counts[word]++
		}
		score := 0.0
		for _, term := range terms {
			if counts[term] > 0 {
				score += 1 + math.Log(float64(counts[term]))
			}
		}
		if score > 0 {
			hits = append(hits, hit{doc.ID, score / math.Sqrt(float64(1+len(tokens)))})
		}
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].score != hits[j].score {
			return hits[i].score > hits[j].score
		}
		return hits[i].id < hits[j].id
	})
	ids := make([]string, 0, len(hits))
	for _, hit := range hits {
		ids = append(ids, hit.id)
	}
	return ids
}
func vectorRank(corpus Corpus, docs [][]float32, query []float32) ([]string, error) {
	type hit struct {
		id    string
		score float64
	}
	hits := make([]hit, 0, len(docs))
	for i, vector := range docs {
		if len(vector) != len(query) {
			return nil, fmt.Errorf("model produced inconsistent dimensions")
		}
		score := 0.0
		for j, value := range vector {
			score += float64(value) * float64(query[j])
		}
		if math.IsNaN(score) || math.IsInf(score, 0) {
			return nil, fmt.Errorf("model produced non-finite similarity")
		}
		hits = append(hits, hit{corpus.Docs[i].ID, score})
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].score != hits[j].score {
			return hits[i].score > hits[j].score
		}
		return hits[i].id < hits[j].id
	})
	ids := make([]string, 0, len(hits))
	for _, hit := range hits {
		ids = append(ids, hit.id)
	}
	return ids, nil
}
func metricsFor(queries []Query, rankings [][]string) Metrics {
	metrics := Metrics{Queries: len(queries)}
	for i, query := range queries {
		relevant := map[string]bool{}
		for _, id := range query.Relevant {
			relevant[id] = true
		}
		for rank, id := range rankings[i] {
			if relevant[id] {
				if rank == 0 {
					metrics.RecallAt1++
				}
				if rank < 5 {
					metrics.RecallAt5++
				}
				metrics.MRR += 1 / float64(rank+1)
				break
			}
		}
	}
	if metrics.Queries > 0 {
		n := float64(metrics.Queries)
		metrics.RecallAt1 /= n
		metrics.RecallAt5 /= n
		metrics.MRR /= n
	}
	return metrics
}
func evaluationRun(corpus Corpus, strategy string, models []string, rankings [][]string) EvaluationRun {
	run := EvaluationRun{Strategy: strategy, Models: models, Overall: metricsFor(corpus.Queries, rankings), ByKind: map[string]Metrics{}}
	for _, kind := range corpus.Kinds() {
		var queries []Query
		var ranks [][]string
		for i, query := range corpus.Queries {
			if query.Kind == kind {
				queries = append(queries, query)
				ranks = append(ranks, rankings[i])
			}
		}
		run.ByKind[kind] = metricsFor(queries, ranks)
	}
	return run
}

// Evaluate runs a small labeled retrieval experiment. It never installs models,
// changes configuration, or sends corpus text over the network.
func Evaluate(ctx context.Context, specs []string, corpus Corpus) (Evaluation, error) {
	if err := corpus.Validate(); err != nil {
		return Evaluation{}, err
	}
	if len(specs) == 0 || len(specs) > 8 {
		return Evaluation{}, fmt.Errorf("evaluate requires 1 to 8 installed or local models")
	}
	report := Evaluation{Corpus: corpus.Name, Digest: corpus.Digest(), Documents: len(corpus.Docs), Queries: len(corpus.Queries), Models: []ModelMeasurement{}, Runs: []EvaluationRun{}, Caveat: "Small labeled experiment, not a general benchmark. Lexical baseline is token overlap, not the production FTS index. Recall metrics are query hit rates. No model is selected automatically."}
	lexical := make([][]string, len(corpus.Queries))
	for i, query := range corpus.Queries {
		lexical[i] = lexicalRank(corpus, query)
	}
	report.Runs = append(report.Runs, evaluationRun(corpus, "lexical-overlap", nil, lexical))
	allRanks := make([][][]string, 0, len(specs))
	identities := make([]string, 0, len(specs))
	texts := make([]string, len(corpus.Docs))
	for i, doc := range corpus.Docs {
		texts[i] = doc.Text
	}
	seen := map[string]bool{}
	for _, spec := range specs {
		if err := ctx.Err(); err != nil {
			return report, err
		}
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		start := time.Now()
		cpuStart, cpuOK := processCPU()
		model, err := Open(ctx, spec)
		if err != nil {
			return report, err
		}
		loadTime := time.Since(start)
		if seen[model.EmbedModelID()] {
			return report, fmt.Errorf("duplicate model identity %s", spec)
		}
		seen[model.EmbedModelID()] = true
		docs, err := model.Embed(ctx, texts)
		if err != nil {
			return report, err
		}
		if len(docs) != len(corpus.Docs) {
			return report, fmt.Errorf("model returned wrong document count")
		}
		ranks := make([][]string, len(corpus.Queries))
		latencies := make([]int64, 0, len(corpus.Queries))
		for i, query := range corpus.Queries {
			start := time.Now()
			vectors, err := model.Embed(ctx, []string{query.Text})
			latencies = append(latencies, time.Since(start).Nanoseconds())
			if err != nil {
				return report, err
			}
			if len(vectors) != 1 {
				return report, fmt.Errorf("model returned wrong query count")
			}
			ranks[i], err = vectorRank(corpus, docs, vectors[0])
			if err != nil {
				return report, err
			}
		}
		runtime.ReadMemStats(&after)
		sort.Slice(latencies, func(i, j int) bool { return latencies[i] < latencies[j] })
		measurement := ModelMeasurement{Info: model.Info(), WallLoadNS: loadTime.Nanoseconds(), HeapDeltaBytes: int64(after.HeapAlloc) - int64(before.HeapAlloc)}
		if len(latencies) > 0 {
			measurement.QueryMedianNS = latencies[len(latencies)/2]
			measurement.QueryP95NS = latencies[(len(latencies)-1)*95/100]
		}
		if cpuEnd, ok := processCPU(); ok && cpuOK {
			measurement.CPUTimeNS = (cpuEnd - cpuStart).Nanoseconds()
		}
		report.Models = append(report.Models, measurement)
		identity := model.EmbedModelID()
		identities = append(identities, identity)
		allRanks = append(allRanks, ranks)
		report.Runs = append(report.Runs, evaluationRun(corpus, "semantic", []string{identity}, ranks))
		hybrid := make([][]string, len(ranks))
		for i := range ranks {
			for _, hit := range Fuse(60, lexical[i], ranks[i]) {
				hybrid[i] = append(hybrid[i], hit.ID)
			}
		}
		report.Runs = append(report.Runs, evaluationRun(corpus, "lexical+semantic-rrf", []string{identity}, hybrid))
	}
	if len(allRanks) > 1 {
		fused := make([][]string, len(corpus.Queries))
		for i := range corpus.Queries {
			lists := [][]string{lexical[i]}
			for _, ranks := range allRanks {
				lists = append(lists, ranks[i])
			}
			for _, hit := range Fuse(60, lists...) {
				fused[i] = append(fused[i], hit.ID)
			}
		}
		report.Runs = append(report.Runs, evaluationRun(corpus, "multi-model-rrf", identities, fused))
	}
	return report, nil
}
