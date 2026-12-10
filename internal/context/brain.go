package context

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"

	"github.com/neur0map/prowl/internal/brain"
	"github.com/neur0map/prowl/internal/knowledge"
)

const (
	brainRecallLimit   = 40
	brainResponseBytes = 256 << 10
	brainBatchNotes    = 128
	brainBatchBytes    = 1 << 20
)

var errBrainBudget = errors.New("memory exceeds the bounded canonical snapshot")

type brainResult struct {
	candidates []Candidate
	more       bool
}

// A batch freezes only its bounded, requested canonical memory candidates, not
// the global catalog or every project's notebook. Access is part of every key.
type brainSnapshot struct {
	recalls map[string]brainResult
	gets    map[string]brainResult
}

func (service *Service) requestContext(ctx context.Context, request Request) context.Context {
	if ctx == nil {
		ctx = request.Context
	}
	if ctx == nil {
		ctx = context.Background()
	}
	session, present := brain.SessionFromContext(ctx)
	if request.SessionID != "" {
		if !present || session != request.SessionID {
			ctx = brain.WithSession(ctx, request.SessionID)
		}
	} else if !present && service.MemorySession != nil {
		ctx = brain.WithSession(ctx, service.MemorySession(ctx))
	}
	if (service.Embedder != nil || service.KnowledgeEmbedder != nil) && ctx.Value(queryEmbeddingsKey{}) == nil {
		ctx = context.WithValue(ctx, queryEmbeddingsKey{}, make(queryEmbeddings))
	}
	return ctx
}

// Execute dispatches one transport request without losing cancellation or its
// shared session key. Search/Get remain compatible with existing consumers.
func (service *Service) Execute(ctx context.Context, request Request) (Packet, error) {
	if len(request.IDs) > 0 {
		if strings.TrimSpace(request.Question) != "" {
			return Packet{}, fmt.Errorf("use a context question or IDs, not both")
		}
		return service.GetContext(ctx, request)
	}
	return service.SearchContext(ctx, request)
}

func (service *Service) reviewedDocuments(docs []*knowledge.Document) []*knowledge.Document {
	if !service.IgnoreAutomatic && service.Brain == nil {
		return docs
	}
	var reviewed []*knowledge.Document
	for _, doc := range docs {
		if doc.Prowl.Source != "automatic" {
			reviewed = append(reviewed, doc)
		}
	}
	return reviewed
}

func (service *Service) brainAccess(ctx context.Context, request Request) brain.Access {
	return brain.Access{Current: service.MemoryOwner, SessionID: brain.SessionID(ctx), Selection: request.MemorySelection, IncludeReusable: true}
}

func brainKey(access brain.Access, query string) string {
	data, _ := json.Marshal(struct {
		Access brain.Access
		Query  string
	}{access, query})
	return string(data)
}

func (service *Service) brainCandidates(ctx context.Context, request Request) ([]Candidate, bool, error) {
	if service.Brain == nil {
		return nil, false, nil
	}
	access := service.brainAccess(ctx, request)
	if service.brainSnapshot != nil {
		result := service.brainSnapshot.recalls[brainKey(access, request.Question)]
		return result.candidates, result.more, nil
	}
	var embedding *brain.Embedding
	model := service.KnowledgeEmbedder
	if model == nil {
		model = service.Embedder
	}
	// The global projection must never use the legacy unversioned fallback.
	if named, ok := model.(interface{ EmbedModelID() string }); ok {
		identity := named.EmbedModelID()
		if strings.TrimSpace(identity) != "" && !strings.HasPrefix(identity, "unversioned:") {
			vectors, err := queryEmbedding(ctx, model, request.Question)
			if err == nil && len(vectors) == 1 && len(vectors[0]) > 0 {
				embedding = &brain.Embedding{ModelID: identity, Values: vectors[0]}
			}
			if err := ctx.Err(); err != nil {
				return nil, false, err
			}
		}
	}
	result, err := service.Brain.Recall(ctx, brain.RecallRequest{Access: access, Query: request.Question, Embedding: embedding, Limit: brainRecallLimit, ResponseBytes: brainResponseBytes, ExcludeAutomatic: service.IgnoreAutomatic})
	if err != nil {
		return nil, false, err
	}
	out := make([]Candidate, 0, len(result.Memories))
	for rank, memory := range result.Memories {
		if memory.Document != nil {
			candidate := brainCandidate(memory)
			candidate.LexicalScore = 10.0 / float64(rank+1)
			out = append(out, candidate)
		}
	}
	return out, result.More, nil
}

func (service *Service) brainByID(ctx context.Context, request Request, id string) (Candidate, bool, error) {
	if service.Brain == nil {
		return Candidate{}, false, nil
	}
	ref, err := brain.ParseRef(id)
	if err != nil {
		return Candidate{}, false, nil
	}
	access := service.brainAccess(ctx, request)
	if service.brainSnapshot != nil {
		result := service.brainSnapshot.gets[brainKey(access, id)]
		if len(result.candidates) == 0 {
			if result.more {
				return Candidate{}, false, errBrainBudget
			}
			return Candidate{}, false, nil
		}
		return result.candidates[0], true, nil
	}
	memory, err := service.Brain.Get(ctx, brain.GetRequest{Access: access, Ref: ref, ResponseBytes: brainResponseBytes, ExcludeAutomatic: service.IgnoreAutomatic})
	if errors.Is(err, brain.ErrCapacity) {
		return Candidate{}, false, errBrainBudget
	}
	if errors.Is(err, brain.ErrNotFound) || errors.Is(err, brain.ErrPolicy) || errors.Is(err, brain.ErrConflict) {
		return Candidate{}, false, nil
	}
	if err != nil {
		return Candidate{}, false, err
	}
	if memory.Document == nil {
		return Candidate{}, false, nil
	}
	return brainCandidate(memory), true, nil
}

func brainCandidate(memory brain.Memory) Candidate {
	doc := memory.Document
	ref := memory.Ref.String()
	summary := doc.Description
	if strings.TrimSpace(summary) == "" {
		summary = firstParagraph(doc.Body)
	}
	summary = compactSynopsis(summary)
	freshness := "observed"
	if memory.Record != nil && memory.Record.Freshness != "" {
		freshness = memory.Record.Freshness
	}
	// Catalog validates canonical bytes and origin evidence. Never re-check a
	// foreign anchor using service.Root or present memory as accepted policy.
	citations := []Citation{{URI: ref, Path: filepath.ToSlash(memory.Note.Path), ContentHash: memory.Note.Hash, Origin: &memory.Origin}}
	for _, evidence := range memory.Evidence {
		anchor := evidence.Anchor
		origin := evidence.Origin
		uri := "brain:v1/" + url.PathEscape(origin.Owner.ProjectID) + "/" + url.PathEscape(origin.Owner.WorktreeID) + "/source?path=" + url.QueryEscape(filepath.ToSlash(anchor.Path))
		if origin.Revision != "" {
			uri += "&revision=" + url.QueryEscape(origin.Revision)
		}
		citations = append(citations, Citation{URI: uri, Path: filepath.ToSlash(anchor.Path), LineStart: anchor.LineStart, LineEnd: anchor.LineEnd, ContentHash: anchor.ContentHash, Origin: &origin})
	}
	return Candidate{Item: Item{ID: ref, Kind: "memory:" + string(memory.Scope), Title: doc.Title, Summary: summary,
		WhySelected: []string{"scoped canonical brain recall; observational memory, not accepted policy"}, Freshness: freshness,
		Confidence: confidenceValue(doc.Prowl.Confidence), Audience: []string{"assistant", "user"}, Citations: citations, DetailResource: ref},
		CompactContent: summary, StandardContent: firstParagraph(doc.Body), FullContent: string(doc.Body)}
}

func (service *Service) snapshotBrain(ctx context.Context, requests []Request) (*brainSnapshot, error) {
	if service.Brain == nil {
		return nil, nil
	}
	snapshot := &brainSnapshot{recalls: map[string]brainResult{}, gets: map[string]brainResult{}}
	remainingBytes, remainingNotes := brainBatchBytes, brainBatchNotes
	canonical := make(map[string]Candidate)
	admit := func(result brainResult) brainResult {
		kept := result.candidates[:0]
		for _, candidate := range result.candidates {
			if pinned, exists := canonical[candidate.ID]; exists {
				pinned.LexicalScore = candidate.LexicalScore
				kept = append(kept, pinned)
				continue
			}
			raw, _ := json.Marshal(candidate)
			if remainingNotes == 0 || len(raw) > remainingBytes {
				result.more = true
				continue
			}
			remainingNotes--
			remainingBytes -= len(raw)
			canonical[candidate.ID] = candidate
			kept = append(kept, candidate)
		}
		clear(result.candidates[len(kept):])
		result.candidates = kept
		return result
	}
	for _, request := range requests {
		requestCtx := request.Context
		if requestCtx == nil {
			requestCtx = service.requestContext(ctx, request)
		}
		if err := requestCtx.Err(); err != nil {
			return nil, err
		}
		access := service.brainAccess(requestCtx, request)
		if len(request.IDs) == 0 {
			key := brainKey(access, request.Question)
			if _, exists := snapshot.recalls[key]; exists {
				continue
			}
			if remainingBytes == 0 || remainingNotes == 0 {
				snapshot.recalls[key] = brainResult{more: true}
				continue
			}
			candidates, more, err := service.brainCandidates(requestCtx, request)
			if err != nil {
				return nil, err
			}
			snapshot.recalls[key] = admit(brainResult{candidates: candidates, more: more})
			continue
		}
		for _, id := range request.IDs {
			if !strings.HasPrefix(id, "brain:") {
				continue
			}
			key := brainKey(access, id)
			if _, exists := snapshot.gets[key]; exists {
				continue
			}
			if remainingBytes == 0 || remainingNotes == 0 {
				snapshot.gets[key] = brainResult{more: true}
				continue
			}
			candidate, found, err := service.brainByID(requestCtx, request, id)
			if errors.Is(err, errBrainBudget) {
				snapshot.gets[key] = brainResult{more: true}
				continue
			}
			if err != nil {
				return nil, err
			}
			result := brainResult{}
			if found {
				result.candidates = []Candidate{candidate}
			}
			snapshot.gets[key] = admit(result)
		}
	}
	return snapshot, nil
}
