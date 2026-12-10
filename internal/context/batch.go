package context

import (
	"context"
	"fmt"

	"github.com/neur0map/prowl/internal/knowledge"
)

func (service *Service) knowledgeDocuments() ([]*knowledge.Document, error) {
	if service.knowledgeSnapshotSet {
		return service.knowledgeSnapshot, nil
	}
	if service.Knowledge == nil {
		return nil, nil
	}
	docs, err := service.Knowledge.List()
	if err != nil {
		return nil, err
	}
	if !service.IgnoreAutomatic {
		return docs, nil
	}
	manual := make([]*knowledge.Document, 0, len(docs))
	for _, doc := range docs {
		if doc.Prowl.Source != "automatic" {
			manual = append(manual, doc)
		}
	}
	return manual, nil
}

// Batch holds one published source generation and one primary knowledge snapshot.
// It deliberately accepts only reads; arbitrary commands are never interpreted.
func (service *Service) Batch(ctx context.Context, requests []Request) ([]Packet, error) {
	if len(requests) < 1 || len(requests) > 16 {
		return nil, fmt.Errorf("batch requires 1 to 16 context requests")
	}
	for i := range requests {
		if err := requests[i].Validate(); err != nil {
			return nil, fmt.Errorf("query %d: %w", i+1, err)
		}
		if len(requests[i].IDs) > 0 && requests[i].Question != "" {
			return nil, fmt.Errorf("query %d: use a question or IDs, not both", i+1)
		}
		if len(requests[i].IDs) == 0 && requests[i].Question == "" {
			return nil, fmt.Errorf("query %d: question or IDs required", i+1)
		}
	}
	for i, request := range requests {
		if request.ResponseBytes != 0 || request.ResponseTokens != 0 {
			return nil, fmt.Errorf("query %d: use the batch's shared response budget, not per-query response limits", i+1)
		}
	}
	var release func()
	var err error
	if service.ReadGuard != nil {
		release, err = service.ReadGuard(ctx)
		if err != nil {
			return nil, err
		}
		defer release()
	}
	if service.RequirePublished {
		if err := service.Store.RequirePublishedGeneration(); err != nil {
			return nil, err
		}
	}
	pinned := service.Pinned()
	pinned.RequirePublished = false
	pinned.knowledgeSnapshot, err = service.knowledgeDocuments()
	if err != nil {
		return nil, err
	}
	pinned.knowledgeSnapshotSet = true
	if _, err := pinned.SyncKnowledge(ctx); err != nil {
		return nil, err
	}
	pinned.knowledgeIndexPinned = true
	out := make([]Packet, 0, len(requests))
	for i, request := range requests {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var packet Packet
		if len(request.IDs) > 0 {
			packet, err = pinned.Get(request)
		} else {
			packet, err = pinned.Search(request)
		}
		if err != nil {
			return nil, fmt.Errorf("query %d: %w", i+1, err)
		}
		out = append(out, packet)
	}
	return out, nil
}
