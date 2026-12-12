package embedded

import (
	"context"
	"encoding/json"

	"github.com/neur0map/prowl/internal/application"
	"github.com/neur0map/prowl/internal/browser"
	"github.com/neur0map/prowl/internal/evidence"
	"github.com/neur0map/prowl/internal/learning"
	"github.com/neur0map/prowl/internal/research"
)

// These aliases keep the application contracts callable by modules outside
// Prowl's internal import boundary, including composite request literals.
type ResearchRequest = application.ResearchRequest
type ExploreRequest = application.ExploreRequest
type GitRequest = application.GitRequest
type BrowserRequest = application.BrowserRequest
type BrowserResult = application.BrowserResult
type BrowserArtifact = application.BrowserArtifact
type BrowserBackend = browser.Backend
type ResearchRecord = research.Record
type ResearchProvenance = research.Provenance
type ProviderResult = research.ProviderResult
type PositiveEvidence = research.PositiveEvidence
type SourceAnchor = learning.Evidence
type BrowserAction = browser.Action
type BrowserActionKind = browser.ActionKind
type BrowserCapability = browser.Capability
type BrowserAXNode = browser.AXNode
type BrowserEvent = browser.Event
type EvidenceSource = evidence.Source
type EvidenceCoverage = evidence.Coverage

const (
	BrowserClick       = browser.Click
	BrowserFill        = browser.Fill
	BrowserPress       = browser.Press
	BrowserWaitVisible = browser.WaitVisible
	BrowserWaitReady   = browser.WaitReady
	BrowserWaitHidden  = browser.WaitHidden
	BrowserWaitDelay   = browser.WaitDelay
)

// WithSession pins an exact session, including an explicitly empty session.
// It does not mutate the process environment or another request's scope.
func WithSession(ctx context.Context, session string) context.Context {
	return application.WithSession(ctx, session)
}

// RunResearch invokes the same source-free operation as CLI/MCP. Polymorphic
// results use public JSON, not inaccessible internal concrete result types.
// NoRetain explicitly selects a fresh stateless read where supported; cached
// evidence always requires the current owner, privacy policy and exact session.
func RunResearch(ctx context.Context, workdir string, req ResearchRequest) (json.RawMessage, error) {
	value, err := application.RunResearch(ctx, workdir, req)
	if err != nil {
		return nil, err
	}
	return json.Marshal(value)
}

// ExploreRepository returns immutable remote Git evidence. Only operation=index
// may initialize semantic services. Authorization is explicit host input, never
// populated from process credentials by this SDK.
func ExploreRepository(ctx context.Context, workdir string, req ExploreRequest) (json.RawMessage, error) {
	value, err := application.ExploreRemote(ctx, workdir, req)
	if err != nil {
		return nil, err
	}
	return json.Marshal(value)
}

// InspectGit reads local immutable Git objects without indexing, models, network
// or repository mutation. Coverage and unavailable reasons remain in the JSON.
func InspectGit(ctx context.Context, workdir string, req GitRequest) (json.RawMessage, error) {
	value, err := application.RunGitEvidence(ctx, workdir, req)
	if err != nil {
		return nil, err
	}
	return json.Marshal(value)
}

// Browse returns normalized page evidence and optional PNG bytes separately.
// Executable, private-network and mutation opt-ins are explicit host authority.
// Capability discovery never starts a browser or source/model services.
func Browse(ctx context.Context, workdir string, req BrowserRequest) (BrowserResult, error) {
	return application.Browse(ctx, workdir, req)
}
