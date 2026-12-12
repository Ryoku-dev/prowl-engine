package application

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"unicode/utf8"

	contextpacket "github.com/neur0map/prowl/internal/context"
	"github.com/neur0map/prowl/internal/netpolicy"
	"github.com/neur0map/prowl/internal/research"
	"github.com/neur0map/prowl/internal/workspace"
)

// cachedResearch is a local-only adapter. Opening the store never begins an
// ingress ticket, resolves a provider, or starts a source/model runtime.
type cachedResearch struct{ start string }

func researchUnavailable(err error) bool {
	return errors.Is(err, research.ErrPolicy) || errors.Is(err, research.ErrNotFound) || errors.Is(err, workspace.ErrNotFound) || errors.Is(err, workspace.ErrExcluded) || errors.Is(err, os.ErrNotExist)
}

func (p cachedResearch) open(ctx context.Context) (*research.Store, research.Access, error) {
	home, err := workspace.BrainHome()
	if err != nil {
		return nil, research.Access{}, err
	}
	info, err := os.Lstat(filepath.Join(home, "research", "research.db"))
	if err != nil {
		return nil, research.Access{}, err
	}
	if !info.Mode().IsRegular() {
		return nil, research.Access{}, research.ErrPolicy
	}
	return OpenResearch(ctx, p.start, netpolicy.Policy{})
}

func (p cachedResearch) Search(ctx context.Context, question string, limit int) ([]contextpacket.ResearchHit, bool, error) {
	ctx = WithSession(ctx, SessionID(ctx))
	store, access, err := p.open(ctx)
	if researchUnavailable(err) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	defer store.Close()
	result, err := store.Search(ctx, research.SearchRequest{Access: access, Query: question, Limit: limit, ResponseBytes: 16384, SnippetBytes: 320})
	if researchUnavailable(err) || errors.Is(err, research.ErrInvalid) {
		return nil, false, nil
	}
	if errors.Is(err, research.ErrBudget) {
		return nil, true, nil
	}
	if err != nil {
		return nil, false, err
	}
	hits := make([]contextpacket.ResearchHit, 0, len(result.Hits))
	for _, hit := range result.Hits {
		hits = append(hits, contextpacket.ResearchHit{Ref: hit.Record.Ref, URI: hit.Record.Source.URI, Title: hit.Record.Title, Snippet: hit.Snippet, Hash: hit.Hash, Offset: hit.Offset, End: hit.End})
	}
	return hits, !result.Coverage.Complete, nil
}

func (p cachedResearch) Get(ctx context.Context, ref string) (contextpacket.ResearchHit, bool, error) {
	ctx = WithSession(ctx, SessionID(ctx))
	store, access, err := p.open(ctx)
	if researchUnavailable(err) {
		return contextpacket.ResearchHit{}, false, nil
	}
	if err != nil {
		return contextpacket.ResearchHit{}, false, err
	}
	defer store.Close()
	id, err := researchID(access, ref)
	if err != nil {
		return contextpacket.ResearchHit{}, false, nil
	}
	record, err := store.Get(ctx, research.GetRequest{Access: access, ID: id})
	if researchUnavailable(err) {
		return contextpacket.ResearchHit{}, false, nil
	}
	if err != nil {
		return contextpacket.ResearchHit{}, false, err
	}
	window, err := store.Recover(ctx, research.WindowRequest{Access: access, ID: id, Representation: "text", Hash: record.TextHash, Limit: 4096})
	if researchUnavailable(err) {
		return contextpacket.ResearchHit{}, false, nil
	}
	if err != nil {
		return contextpacket.ResearchHit{}, false, err
	}
	data := window.Data
	for len(data) > 0 && !utf8.Valid(data) {
		data = data[:len(data)-1]
	}
	return contextpacket.ResearchHit{Ref: record.Ref, URI: record.Source.URI, Title: record.Title, Snippet: string(data), Hash: window.Hash, Offset: window.Offset, End: window.Offset + len(data)}, true, nil
}
