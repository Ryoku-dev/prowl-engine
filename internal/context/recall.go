package context

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/neur0map/prowl/internal/assist"
	"github.com/neur0map/prowl/internal/knowledge"
	"github.com/neur0map/prowl/internal/learning"
	"github.com/neur0map/prowl/internal/store"
)

type KnowledgeSyncStats struct {
	Documents         int `json:"documents"`
	Updated           int `json:"updated"`
	Embedded          int `json:"embedded"`
	EmbeddingFailures int `json:"embedding_failures"`
}

func modelIdentity(model assist.Embedder) string {
	if model == nil {
		return ""
	}
	if named, ok := model.(interface{ EmbedModelID() string }); ok {
		return named.EmbedModelID()
	}
	return "unversioned:" + fmt.Sprintf("%T", model)
}

type queryEmbeddingsKey struct{}
type queryEmbeddingKey struct{ model, question string }
type queryEmbeddingResult struct {
	vectors [][]float32
	err     error
}
type queryEmbeddings map[queryEmbeddingKey]queryEmbeddingResult

// Share one caller-owned query embedding across source, reviewed knowledge and
// brain recall. Only explicit stable model identities can share cached vectors.
func queryEmbedding(ctx context.Context, model assist.Embedder, question string) ([][]float32, error) {
	identity := modelIdentity(model)
	cache, _ := ctx.Value(queryEmbeddingsKey{}).(queryEmbeddings)
	key := queryEmbeddingKey{identity, question}
	if strings.TrimSpace(identity) == "" || strings.HasPrefix(identity, "unversioned:") {
		cache = nil
	}
	if cached, found := cache[key]; found {
		return cached.vectors, cached.err
	}
	vectors, err := model.Embed(ctx, []string{question})
	if cache != nil {
		cache[key] = queryEmbeddingResult{vectors, err}
	}
	return vectors, err
}

func (service *Service) now() time.Time {
	if service.Now != nil {
		return service.Now()
	}
	return time.Now()
}

func (service *Service) SyncKnowledge(ctx context.Context) (KnowledgeSyncStats, error) {
	stats := KnowledgeSyncStats{}
	if service.Store == nil || service.Knowledge == nil {
		return stats, nil
	}
	docs, err := service.knowledgeDocuments()
	if err != nil {
		return stats, err
	}
	prior, err := service.Store.KnowledgeSearchHashes(ctx)
	if err != nil {
		return stats, err
	}
	model := service.KnowledgeEmbedder
	if model == nil {
		model = service.Embedder
	}
	modelID := modelIdentity(model)
	var updates []store.KnowledgeText
	retain := make([]string, 0, len(docs))
	for _, doc := range docs {
		if err := ctx.Err(); err != nil {
			return stats, err
		}
		if !learning.Eligible(doc, service.Root, service.now()) {
			continue
		}
		id := doc.Prowl.ID
		if id == "" {
			id = strings.TrimSuffix(doc.Path, ".md")
		}
		retain = append(retain, id)
		stats.Documents++
		summary := doc.Description
		if strings.TrimSpace(summary) == "" {
			summary = firstParagraph(doc.Body)
		}
		title := doc.Title + " " + strings.Join(doc.Tags, " ")
		hashBytes := sha256.Sum256([]byte(title + "\x00" + summary + "\x00" + string(doc.Body)))
		hash := hex.EncodeToString(hashBytes[:])
		if prior[id] == hash+"\x00"+modelID && !strings.HasPrefix(modelID, "unversioned:") {
			continue
		}
		row := store.KnowledgeText{ID: id, Path: doc.Path, Title: title, Summary: summary, Body: string(doc.Body), Hash: hash, Model: modelID}
		if model != nil {
			vectors, embedErr := model.Embed(ctx, []string{title + "\n" + summary + "\n" + string(doc.Body)})
			if embedErr == nil && len(vectors) == 1 && len(vectors[0]) > 0 {
				row.Vector = vectors[0]
				stats.Embedded++
			} else {
				row.Model = ""
				stats.EmbeddingFailures++
			}
		}
		updates = append(updates, row)
		stats.Updated++
	}
	changed := len(updates) > 0 || len(retain) != len(prior)
	if !changed {
		for _, id := range retain {
			if _, ok := prior[id]; !ok {
				changed = true
				break
			}
		}
	}
	if changed {
		if err := service.Store.PutKnowledgeSearch(ctx, updates, retain); err != nil {
			return stats, err
		}
	}
	return stats, nil
}

func (service *Service) indexedKnowledgeCandidates(question string) ([]Candidate, error) {
	return service.indexedKnowledgeCandidatesContext(context.Background(), question)
}

func (service *Service) indexedKnowledgeCandidatesContext(ctx context.Context, question string) ([]Candidate, error) {
	if service.Store == nil || service.Knowledge == nil || strings.TrimSpace(question) == "" {
		return service.knowledgeCandidates(question)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !service.knowledgeIndexPinned {
		if _, err := service.SyncKnowledge(ctx); err != nil {
			return nil, err
		}
	}
	lexical, err := service.Store.SearchKnowledgeText(ctx, question, 40)
	if err != nil {
		return nil, err
	}
	var semantic []string
	model := service.KnowledgeEmbedder
	if model == nil {
		model = service.Embedder
	}
	if model != nil {
		vectors, err := queryEmbedding(ctx, model, question)
		if err == nil && len(vectors) == 1 {
			semantic, err = service.Store.SearchKnowledgeVectors(ctx, vectors[0], modelIdentity(model), 20)
			if err != nil {
				return nil, err
			}
		}
	}
	ids := fusedIDs(lexical, semantic)
	if len(ids) > 40 {
		ids = ids[:40]
	}
	paths, err := service.Store.KnowledgeSearchPaths(ctx, ids)
	if err != nil {
		return nil, err
	}
	docs := make([]*knowledge.Document, 0, len(paths))
	snapshot := map[string]*knowledge.Document{}
	if service.knowledgeSnapshotSet {
		for _, doc := range service.knowledgeSnapshot {
			snapshot[doc.Path] = doc
		}
	}
	for _, id := range ids {
		path := paths[id]
		if path == "" {
			continue
		}
		doc := snapshot[path]
		if doc == nil {
			doc, err = service.Knowledge.Read(path)
			if err != nil {
				return nil, err
			}
		}
		docs = append(docs, doc)
	}
	candidates := knowledgeCandidatesFromDocuments(service.reviewedDocuments(docs), service.Root, "", nil)
	positions := map[string]int{}
	for index, id := range ids {
		positions["concept:"+id] = index
	}
	for i := range candidates {
		candidates[i].LexicalScore += 10.0 / float64(1+positions[candidates[i].ID])
		candidates[i].WhySelected = []string{"indexed lexical/Potion knowledge recall"}
	}
	// Sandboxed or additional repositories retain their own rooted read path;
	// they are not copied into the primary workspace's derived search table.
	if len(service.AdditionalKnowledge) > 0 || len(service.ProjectLocalKnowledge) > 0 {
		copy := *service
		copy.Knowledge = nil
		copy.knowledgeSnapshotSet = false
		extra, err := copy.knowledgeCandidates(question)
		if err != nil {
			return nil, err
		}
		candidates = append(candidates, extra...)
	}
	return candidates, nil
}

func fusedIDs(lists ...[]string) []string {
	scores := map[string]float64{}
	for _, list := range lists {
		seen := map[string]bool{}
		for rank, id := range list {
			if seen[id] {
				continue
			}
			seen[id] = true
			scores[id] += 1.0 / float64(60+rank+1)
		}
	}
	ids := make([]string, 0, len(scores))
	for id := range scores {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		if scores[ids[i]] != scores[ids[j]] {
			return scores[ids[i]] > scores[ids[j]]
		}
		return ids[i] < ids[j]
	})
	return ids
}

func (service *Service) semanticSourceCandidates(question string, limit int) ([]Candidate, error) {
	return service.semanticSourceCandidatesContext(context.Background(), question, limit)
}

func (service *Service) semanticSourceCandidatesContext(ctx context.Context, question string, limit int) ([]Candidate, error) {
	if service.Store == nil || service.Embedder == nil || !service.Store.VectorsReady() {
		return nil, nil
	}
	stored, err := service.Store.GetMeta("embed_model")
	if err != nil {
		return nil, err
	}
	if stored != modelIdentity(service.Embedder) {
		return nil, nil
	}
	vectors, err := queryEmbedding(ctx, service.Embedder, question)
	if err != nil || len(vectors) != 1 {
		return nil, nil
	}
	hits, err := service.Store.VectorSearch(vectors[0], limit)
	if err != nil {
		return nil, err
	}
	out := make([]Candidate, 0, len(hits))
	for rank, hit := range hits {
		chunk, found, err := service.Store.ChunkContaining(hit.File, hit.StartLine)
		if err != nil {
			return nil, err
		}
		if !found {
			continue
		}
		end := citationEndLine(chunk.StartLine, chunk.Text)
		out = append(out, Candidate{Item: Item{ID: sourceID(chunk.File, chunk.StartLine, chunk.Text), Kind: "source", Title: chunk.File, Summary: firstParagraph([]byte(chunk.Text)), WhySelected: []string{"Potion semantic source recall"}, Freshness: "current", Confidence: 1, Audience: []string{"assistant", "user"}, Citations: []Citation{{URI: sourceResourceURI(chunk.File), Path: chunk.File, LineStart: chunk.StartLine, LineEnd: end}}, DetailResource: sourceResourceURI(chunk.File)}, CompactContent: firstParagraph([]byte(chunk.Text)), StandardContent: chunk.Text, FullContent: chunk.Text, SemanticScore: 1.0 / float64(rank+1)})
	}
	return out, nil
}

func fuseSourceCandidates(lexical, semantic []Candidate) []Candidate {
	byID := map[string]Candidate{}
	lists := make([][]string, 2)
	for i, list := range [][]Candidate{lexical, semantic} {
		for _, candidate := range list {
			lists[i] = append(lists[i], candidate.ID)
			prior, exists := byID[candidate.ID]
			if !exists {
				byID[candidate.ID] = candidate
			} else {
				prior.SemanticScore = candidate.SemanticScore
				prior.WhySelected = uniqueStrings(append(prior.WhySelected, candidate.WhySelected...))
				byID[candidate.ID] = prior
			}
		}
	}
	ids := fusedIDs(lists...)
	out := make([]Candidate, 0, len(ids))
	for _, id := range ids {
		out = append(out, byID[id])
	}
	return out
}
