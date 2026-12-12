package application

import (
	"context"
	"errors"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/neur0map/prowl/internal/evidence"
	"github.com/neur0map/prowl/internal/netpolicy"
	"github.com/neur0map/prowl/internal/research"
)

// OpenResearch resolves identity without initializing a project index. The
// caller keeps its session-bound context for the lifetime of this request.
func OpenResearch(ctx context.Context, start string, policy netpolicy.Policy) (*research.Store, research.Access, error) {
	ws, err := ResolveBrainWorkspace(ctx, start)
	if err != nil {
		return nil, research.Access{}, err
	}
	access := research.Access{Owner: brainOwner(ws), SessionID: SessionID(ctx)}
	if access.Owner.ProjectID == "" || access.Owner.WorktreeID == "" {
		return nil, access, research.ErrPolicy
	}
	s, err := research.Open(ctx, research.Options{Owner: access.Owner, Network: policy})
	return s, access, err
}

type ResearchRequest struct {
	Operation      string                    `json:"operation"`
	URL            string                    `json:"url,omitempty"`
	Provider       string                    `json:"provider,omitempty"`
	Endpoint       string                    `json:"endpoint,omitempty"`
	Query          string                    `json:"query,omitempty"`
	ID             string                    `json:"id,omitempty"`
	IDs            []string                  `json:"ids,omitempty"`
	Hash           string                    `json:"hash,omitempty"`
	Representation string                    `json:"representation,omitempty"`
	Limit          int                       `json:"limit,omitempty"`
	Offset         int                       `json:"offset,omitempty"`
	ResponseBytes  int                       `json:"response_bytes,omitempty"`
	NoRetain       bool                      `json:"no_retain,omitempty"`
	AllowPrivate   bool                      `json:"allow_private,omitempty"`
	Results        []research.ProviderResult `json:"results,omitempty"`
	Summary        string                    `json:"summary,omitempty"`
	Evidence       research.PositiveEvidence `json:"evidence,omitzero"`
}

func researchID(a research.Access, id string) (string, error) {
	if !strings.HasPrefix(id, "research:") {
		return id, nil
	}
	ref, err := research.ParseRef(id)
	if err != nil {
		return "", err
	}
	if ref.Owner != a.Owner || ref.SessionID != a.SessionID {
		return "", research.ErrPolicy
	}
	return ref.ID, nil
}

func RunResearch(ctx context.Context, start string, req ResearchRequest) (any, error) {
	ctx = WithSession(ctx, SessionID(ctx))
	policy := netpolicy.Policy{AllowPrivate: req.AllowPrivate}
	if req.ResponseBytes < 0 || req.ResponseBytes > 1<<20 || req.Limit < 0 || req.Offset < 0 {
		return nil, research.ErrInvalid
	}
	if req.ResponseBytes == 0 {
		req.ResponseBytes = 64 << 10
	}
	switch req.Operation {
	case "search":
		return searchWeb(ctx, start, policy, req)
	case "fetch":
		if req.Limit > 1<<20 {
			return nil, research.ErrInvalid
		}
		if req.NoRetain {
			page, err := research.Read(ctx, research.ReadOptions{Network: policy}, research.ReadRequest{URL: req.URL, Explicit: true})
			if err != nil {
				return nil, err
			}
			limit := req.Limit
			if limit == 0 {
				limit = min(8192, max(1, req.ResponseBytes/4))
			}
			coverage := evidence.Coverage{Complete: true}
			if len(page.Text) > limit {
				for limit > 0 && !utf8.RuneStart(page.Text[limit]) {
					limit--
				}
				page.Text = page.Text[:limit]
				coverage.Complete = false
				coverage.Reason = "preview byte limit"
			}
			return struct {
				Source   evidence.Source   `json:"source"`
				Title    string            `json:"title"`
				Text     string            `json:"text"`
				TextHash string            `json:"text_hash"`
				Retained bool              `json:"retained"`
				Coverage evidence.Coverage `json:"coverage"`
			}{page.Source, page.Title, page.Text, page.TextHash, false, coverage}, nil
		}
	case "ingest", "recall", "list", "show", "maintain", "forget", "clear", "corroborate":
		if req.NoRetain {
			return nil, research.ErrInvalid
		}
	default:
		return nil, research.ErrInvalid
	}
	store, a, err := OpenResearch(ctx, start, policy)
	if err != nil {
		return nil, err
	}
	defer store.Close()
	id, err := researchID(a, req.ID)
	if err != nil {
		return nil, err
	}
	switch req.Operation {
	case "fetch":
		result, err := store.Fetch(ctx, research.FetchRequest{Access: a, URL: req.URL})
		if err != nil {
			return nil, err
		}
		return researchWindow(ctx, store, a, result.Record.ID, "text", result.Record.TextHash, 0, req.Limit, req.ResponseBytes, result.NotModified)
	case "ingest":
		ticket, err := store.Begin(ctx, a)
		if err != nil {
			return nil, err
		}
		return store.IngestResults(ctx, research.IngestResultsRequest{Access: a, Ticket: ticket, Provider: req.Provider, Results: req.Results})
	case "recall":
		return store.Search(ctx, research.SearchRequest{Access: a, Query: req.Query, Limit: req.Limit, ResponseBytes: req.ResponseBytes})
	case "list":
		return store.List(ctx, a, req.Limit, req.ResponseBytes)
	case "show":
		if req.Hash == "" {
			if req.Offset != 0 || req.Representation != "" || req.Limit != 0 {
				return nil, errors.New("supply the representation hash to recover bytes")
			}
			return store.Get(ctx, research.GetRequest{Access: a, ID: id})
		}
		return researchWindow(ctx, store, a, id, req.Representation, req.Hash, req.Offset, req.Limit, req.ResponseBytes, false)
	case "maintain":
		if _, err := store.Begin(ctx, a); err != nil && !errors.Is(err, research.ErrPolicy) {
			return nil, err
		}
		return store.RetryPurge(ctx, a)
	case "forget":
		ids := make([]string, len(req.IDs))
		for i, ref := range req.IDs {
			ids[i], err = researchID(a, ref)
			if err != nil {
				return nil, err
			}
		}
		return store.Forget(ctx, research.ForgetRequest{Access: a, IDs: ids})
	case "clear":
		return store.Clear(ctx, a)
	case "corroborate":
		return store.Promote(ctx, research.PromoteRequest{Access: a, ID: id, Summary: req.Summary, Evidence: req.Evidence})
	}
	return nil, research.ErrInvalid
}

// Keep text readable to agents. Exact raw or split UTF-8 windows use base64
// rather than silently replacing bytes at either edge of a requested span.
func researchWindow(ctx context.Context, s *research.Store, a research.Access, id, representation, hash string, offset, limit, budget int, notModified bool) (any, error) {
	if representation == "" {
		representation = "text"
	}
	if limit == 0 {
		limit = min(8192, max(1, budget/4))
	}
	w, err := s.Recover(ctx, research.WindowRequest{Access: a, ID: id, Representation: representation, Hash: hash, Offset: offset, Limit: limit})
	if err != nil {
		return nil, err
	}
	var text string
	if representation == "text" && utf8.Valid(w.Data) {
		text = string(w.Data)
		w.Data = nil
	}
	return struct {
		research.Window
		Text        string `json:"text,omitempty"`
		NotModified bool   `json:"not_modified,omitempty"`
	}{w, text, notModified}, nil
}

func searchWeb(ctx context.Context, start string, policy netpolicy.Policy, req ResearchRequest) (any, error) {
	q := research.ProviderQuery{Query: req.Query, Explicit: true, Limit: req.Limit}
	if err := research.ValidateProviderQuery(q); err != nil {
		return nil, err
	}
	var provider research.Provider
	var err error
	switch req.Provider {
	case "brave":
		if req.Endpoint != "" || req.AllowPrivate {
			return nil, research.ErrInvalid
		}
		key := os.Getenv("PROWL_BRAVE_API_KEY")
		if key == "" {
			return nil, errors.New("Brave requires PROWL_BRAVE_API_KEY")
		}
		provider, err = research.NewBrave(research.BraveOptions{APIKey: key})
	case "searxng":
		provider, err = research.NewSearXNG(research.SearXNGOptions{Endpoint: req.Endpoint, Network: policy})
	default:
		return nil, errors.New("choose a search provider: brave or searxng")
	}
	if err != nil {
		return nil, err
	}
	var s *research.Store
	var a research.Access
	var ticket research.Ticket
	if !req.NoRetain {
		s, a, err = OpenResearch(ctx, start, policy)
		if err != nil {
			return nil, err
		}
		defer s.Close()
		ticket, err = s.Begin(ctx, a)
		if err != nil {
			return nil, err
		}
	}
	results, err := provider.Search(ctx, q)
	if err != nil {
		return nil, err
	}
	out := struct {
		Trust   string                    `json:"trust"`
		Results []research.ProviderResult `json:"results"`
		Refs    []string                  `json:"refs,omitempty"`
	}{Trust: research.ExternalTrust, Results: results}
	if s != nil {
		records, err := s.IngestResults(ctx, research.IngestResultsRequest{Access: a, Ticket: ticket, Provider: provider.Name(), Results: results})
		if err != nil {
			return nil, err
		}
		for _, r := range records {
			out.Refs = append(out.Refs, r.Ref)
		}
	}
	return out, nil
}
