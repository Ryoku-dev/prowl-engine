package context

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/neur0map/prowl/internal/assist"
	"github.com/neur0map/prowl/internal/brain"
	"github.com/neur0map/prowl/internal/knowledge"
	"github.com/neur0map/prowl/internal/store"
)

// Service compiles the same packet for every transport without a model.
type Service struct {
	Store                 *store.Store
	Knowledge             *knowledge.Repository
	AdditionalKnowledge   []*knowledge.Repository
	ProjectLocalKnowledge []*knowledge.Document
	ProjectLocalRoot      *os.Root
	Root                  string
	Brain                 *brain.Catalog
	MemoryOwner           brain.Owner
	// MemorySession resolves transport-specific session defaults at the request
	// boundary. Retrieval itself never reads environment variables.
	MemorySession        func(context.Context) string
	Research             CachedResearch
	brainSnapshot        *brainSnapshot
	Estimator            CostEstimator
	Tracer               Tracer
	Reranker             SemanticReranker
	Embedder             assist.Embedder
	KnowledgeEmbedder    assist.Embedder
	Now                  func() time.Time
	knowledgeSnapshot    []*knowledge.Document
	knowledgeSnapshotSet bool
	knowledgeIndexPinned bool
	IgnoreAutomatic      bool
	OnSearch             func(context.Context, Request, Packet)
	// RequirePublished rejects structural reads while a failed refresh is
	// awaiting repair. Low-level callers remain compatible by leaving it false.
	RequirePublished bool
	ReadGuard        store.ReadGuard
}

func (service *Service) beginRead(ctx context.Context) (func(), error) {
	if service.ReadGuard == nil {
		return func() {}, nil
	}
	return service.ReadGuard(ctx)
}

func (service *Service) knowledgeCandidates(question string) ([]Candidate, error) {
	docs, err := service.knowledgeDocuments()
	if err != nil {
		return nil, err
	}
	primary := knowledgeCandidatesFromDocuments(docs, service.Root, question, nil)
	for index, repository := range service.AdditionalKnowledge {
		var docs []*knowledge.Document
		if repository != nil {
			docs, err = repository.List()
		}
		extra := knowledgeCandidatesFromDocuments(service.reviewedDocuments(docs), service.Root, question, nil)
		if err != nil {
			return nil, err
		}
		for i := range extra {
			id := fmt.Sprintf("external:%d:%s", index, strings.TrimPrefix(extra[i].ID, "concept:"))
			extra[i].ID = "concept:" + id
			extra[i].DetailResource = conceptResourceURI(id)
			if len(extra[i].Citations) > 0 {
				extra[i].Citations[0].URI = extra[i].DetailResource
			}
			extra[i].WhySelected = append(extra[i].WhySelected, "existing project knowledge")
		}
		primary = append(primary, extra...)
	}
	local := knowledgeCandidatesFromDocuments(service.reviewedDocuments(service.ProjectLocalKnowledge), service.Root, question, service.ProjectLocalRoot)
	for i := range local {
		local[i].WhySelected = append(local[i].WhySelected, "project-local knowledge only")
		if len(local[i].Citations) > 0 {
			path := filepath.ToSlash(filepath.Join(".prowl", "knowledge", local[i].Citations[0].Path))
			local[i].ID = "project-local:" + base64.RawURLEncoding.EncodeToString([]byte(path))
			local[i].DetailResource = sourceResourceURI(path)
			local[i].Citations[0].Path = path
			local[i].Citations[0].URI = local[i].DetailResource
		}
	}
	primary = append(primary, local...)
	return primary, nil
}

// Search retrieves, ranks, and packs curated knowledge plus raw source evidence.
func (service *Service) Search(request Request) (packet Packet, err error) {
	return service.SearchContext(request.Context, request)
}

// SearchContext retrieves source, reviewed policy, and scoped observational
// memory using the actual execution context.
func (service *Service) SearchContext(ctx context.Context, request Request) (packet Packet, err error) {
	ctx = service.requestContext(ctx, request)
	request.Context = ctx
	if err := ctx.Err(); err != nil {
		return Packet{}, err
	}
	release, err := service.beginRead(ctx)
	if err != nil {
		return Packet{}, err
	}
	defer release()
	started := time.Now()
	defer service.recordTrace(request, &packet, &err, started)
	if service.RequirePublished {
		if err := service.Store.RequirePublishedGeneration(); err != nil {
			return Packet{}, err
		}
	}
	if strings.TrimSpace(request.Question) == "" {
		return Packet{}, fmt.Errorf("context search question is required")
	}
	if err := request.Validate(); err != nil {
		return Packet{}, err
	}
	named, err := symbolCandidates(service.Store, service.Root, request.Question)
	if err != nil {
		return Packet{}, err
	}
	curated, err := service.indexedKnowledgeCandidatesContext(ctx, request.Question)
	if err != nil {
		return Packet{}, err
	}
	sources, err := sourceCandidates(service.Store, request.Question, 40)
	if err != nil {
		return Packet{}, err
	}
	semantic, err := service.semanticSourceCandidatesContext(ctx, request.Question, 24)
	if err != nil {
		return Packet{}, err
	}
	sources = fuseSourceCandidates(sources, semantic)
	graph, err := graphCandidates(service.Store, sources, 8)
	if err != nil {
		return Packet{}, err
	}
	candidates := append(append(append(named, curated...), sources...), graph...)
	covered := map[string]bool{}
	for _, candidate := range candidates {
		if len(candidate.Citations) > 0 {
			covered[candidate.Citations[0].Path] = true
		}
	}
	paths, err := pathCandidates(service.Store, request.Question, covered, 8)
	if err != nil {
		return Packet{}, err
	}
	candidates = append(candidates, paths...)
	applySymbolMatch(candidates, service.Store, request.Question)
	applyPathMatch(candidates, request.Question)
	memories, more, err := service.brainCandidates(ctx, request)
	if err != nil {
		return Packet{}, err
	}
	candidates = append(candidates, memories...)
	reranker := service.Reranker
	if request.Reranker != nil {
		reranker = request.Reranker
	}
	candidates = applySemanticScores(request.Question, candidates, reranker)
	external, researchMore, err := service.researchCandidates(ctx, request)
	if err != nil {
		return Packet{}, err
	}
	candidates = append(candidates, external...)
	packet, err = Pack(request, candidates, service.Estimator)
	if err != nil {
		return Packet{}, err
	}
	if researchMore {
		packet.Omitted["research_scan"]++
		packet.Next = append(packet.Next, "More scoped untrusted research may match; use prowl research recall.")
	}
	if more {
		packet.Omitted["memory_scan"]++
		packet.Next = append(packet.Next, "More scoped memory may match; refine the question or use prowl brain recall.")
	}
	packet.TraceID = newTraceID()
	service.finishPacket(request, &packet)
	if service.OnSearch != nil {
		service.OnSearch(ctx, request, packet)
	}
	return packet, nil
}

// Get fetches selected IDs with the same budget and packet contract.
func (service *Service) Get(request Request) (packet Packet, err error) {
	return service.GetContext(request.Context, request)
}

// GetContext recovers qualified memory refs without resolving their anchors
// against the requesting service's source root.
func (service *Service) GetContext(ctx context.Context, request Request) (packet Packet, err error) {
	ctx = service.requestContext(ctx, request)
	request.Context = ctx
	if err := ctx.Err(); err != nil {
		return Packet{}, err
	}
	release, err := service.beginRead(ctx)
	if err != nil {
		return Packet{}, err
	}
	defer release()
	started := time.Now()
	defer service.recordTrace(request, &packet, &err, started)
	if service.RequirePublished {
		if err := service.Store.RequirePublishedGeneration(); err != nil {
			return Packet{}, err
		}
	}
	if len(request.IDs) == 0 {
		return Packet{}, fmt.Errorf("context get requires at least one id")
	}
	if err := request.Validate(); err != nil {
		return Packet{}, err
	}
	allKnowledge, err := service.knowledgeCandidates("")
	if err != nil {
		return Packet{}, err
	}
	knowledgeByID := map[string]Candidate{}
	for _, candidate := range allKnowledge {
		knowledgeByID[candidate.ID] = candidate
	}
	var candidates []Candidate
	missing := 0
	stale := 0
	var memoryOmittedIDs []string
	memoryBudget := 0
	for _, id := range request.IDs {
		if strings.HasPrefix(id, "research:") {
			candidate, ok, getErr := service.researchByID(ctx, id)
			if getErr != nil {
				return Packet{}, getErr
			}
			if !ok {
				missing++
				continue
			}
			candidate.DirectMatch = true
			candidates = append(candidates, candidate)
			continue
		}
		if strings.HasPrefix(id, "brain:") {
			candidate, ok, getErr := service.brainByID(ctx, request, id)
			if errors.Is(getErr, errBrainBudget) {
				memoryBudget++
				if len(memoryOmittedIDs) < 8 {
					memoryOmittedIDs = append(memoryOmittedIDs, id)
				}
				continue
			}
			if getErr != nil {
				return Packet{}, getErr
			}
			if !ok {
				missing++
				continue
			}
			candidate.DirectMatch = true
			candidates = append(candidates, candidate)
			continue
		}
		if candidate, ok := knowledgeByID[id]; ok {
			candidate.DirectMatch = true
			candidates = append(candidates, candidate)
			continue
		}
		candidate, ok, err := service.sourceByID(id)
		if strings.HasPrefix(id, "symbol:") {
			candidate, ok, err = service.symbolByID(id)
		}
		if errors.Is(err, errStaleSourceID) {
			stale++
			continue
		}
		if err != nil {
			return Packet{}, err
		}
		if !ok {
			missing++
			continue
		}
		candidate.DirectMatch = true
		candidates = append(candidates, candidate)
	}
	packet, err = Pack(request, candidates, service.Estimator)
	if err != nil {
		return Packet{}, err
	}
	if memoryBudget > 0 {
		packet.Omitted["memory_budget"] = memoryBudget
		packet.OmittedIDs = uniqueStrings(append(packet.OmittedIDs, memoryOmittedIDs...))
		if len(packet.OmittedIDs) > 8 {
			packet.OmittedIDs = packet.OmittedIDs[:8]
		}
		packet.Next = append(packet.Next, "Recover qualified memory with prowl brain show REF using a bounded window.")
	}
	if stale > 0 {
		packet.Omitted["stale"] = stale
		packet.Next = append(packet.Next, "Source changed: rerun context search to obtain current IDs.")
	}
	if missing > 0 {
		packet.Omitted["not_found"] = missing
	}
	packet.TraceID = newTraceID()
	service.finishPacket(request, &packet)
	return packet, nil
}

func (service *Service) recordTrace(request Request, packet *Packet, operationErr *error, started time.Time) {
	if service.Tracer == nil {
		return
	}
	if packet.TraceID == "" {
		packet.TraceID = newTraceID()
	}
	status, errorCode := "success", ""
	if *operationErr != nil {
		status, errorCode = "error", "context_error"
	}
	_ = service.Tracer.Record(TraceEvent{Request: request, Packet: *packet, Status: status, ErrorCode: errorCode, Duration: time.Since(started)})
}

func (service *Service) sourceByID(id string) (Candidate, bool, error) {
	if service.Store == nil || !strings.HasPrefix(id, "source:") {
		return Candidate{}, false, nil
	}
	valueID := strings.TrimPrefix(id, "source:")
	parts := strings.Split(valueID, ".")
	if len(parts) != 2 || len(parts[1]) != 64 {
		return Candidate{}, false, nil
	}
	decoded, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return Candidate{}, false, nil
	}
	value := string(decoded)
	separator := strings.LastIndex(value, ":")
	if separator < 1 {
		return Candidate{}, false, nil
	}
	line, err := strconv.Atoi(value[separator+1:])
	if err != nil {
		return Candidate{}, false, nil
	}
	chunk, ok, err := service.Store.ChunkAt(filepath.ToSlash(value[:separator]), line)
	if err != nil {
		return Candidate{}, false, err
	}
	if !ok {
		return Candidate{}, false, errStaleSourceID
	}
	if sourceID(chunk.File, chunk.StartLine, chunk.Text) != id {
		return Candidate{}, false, errStaleSourceID
	}
	end := citationEndLine(chunk.StartLine, chunk.Text)
	return Candidate{
		Item: Item{
			ID: id, Kind: "source", Title: filepath.ToSlash(chunk.File), Summary: firstParagraph([]byte(chunk.Text)),
			WhySelected: []string{"selected source ID"}, Freshness: "current", Confidence: 1,
			Audience:       []string{"assistant", "user"},
			Citations:      []Citation{{URI: sourceResourceURI(chunk.File), Path: filepath.ToSlash(chunk.File), LineStart: chunk.StartLine, LineEnd: end}},
			DetailResource: sourceResourceURI(chunk.File),
		},
		CompactContent: firstParagraph([]byte(chunk.Text)), StandardContent: chunk.Text, FullContent: chunk.Text,
	}, true, nil
}

var errStaleSourceID = errors.New("source continuation no longer matches the indexed content")

func newTraceID() string {
	var data [12]byte
	if _, err := rand.Read(data[:]); err != nil {
		return "trace-unavailable"
	}
	return hex.EncodeToString(data[:])
}
