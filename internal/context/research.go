package context

import "context"

// CachedResearch supplies only local, currently authorized external evidence.
// Implementations must apply exact owner/session and live policy before limits.
// It deliberately has no fetching, provider, ingestion, or promotion operation.
type CachedResearch interface {
	Search(context.Context, string, int) ([]ResearchHit, bool, error)
	Get(context.Context, string) (ResearchHit, bool, error)
}

// ResearchHit identifies an exact normalized-text byte window. Hash covers the
// entire representation, not just Snippet. Ref is qualified recovery data.
type ResearchHit struct {
	Ref, URI, Title, Snippet, Hash string
	Offset, End                    int
}

func researchCandidate(hit ResearchHit) Candidate {
	return Candidate{Item: Item{
		ID: hit.Ref, Kind: "research", Title: hit.Title,
		Summary:     "Cached normalized-text window. External untrusted observation; not verified code evidence or accepted policy.",
		WhySelected: []string{"scoped cached research; no provider invoked"},
		Freshness:   "cached", Confidence: 0,
		Citations:      []Citation{{URI: hit.Ref, Path: hit.URI, ContentHash: hit.Hash, ByteOffset: hit.Offset, ByteEnd: hit.End}},
		DetailResource: hit.Ref,
	}, CompactContent: hit.Snippet, StandardContent: hit.Snippet, FullContent: hit.Snippet}
}

func (service *Service) researchCandidates(ctx context.Context, request Request) ([]Candidate, bool, error) {
	if service.Research == nil || service.IgnoreAutomatic {
		return nil, false, nil
	}
	hits, more, err := service.Research.Search(ctx, request.Question, 4)
	if err != nil {
		return nil, false, err
	}
	out := make([]Candidate, 0, len(hits))
	for _, hit := range hits {
		out = append(out, researchCandidate(hit))
	}
	return out, more, nil
}

func (service *Service) researchByID(ctx context.Context, ref string) (Candidate, bool, error) {
	if service.Research == nil || service.IgnoreAutomatic {
		return Candidate{}, false, nil
	}
	hit, ok, err := service.Research.Get(ctx, ref)
	if err != nil || !ok {
		return Candidate{}, false, err
	}
	return researchCandidate(hit), true, nil
}
