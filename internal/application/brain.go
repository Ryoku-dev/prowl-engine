package application

import (
	"context"
	"os"
	"sync"

	"github.com/neur0map/prowl/internal/brain"
	"github.com/neur0map/prowl/internal/workspace"
)

// Brain is the memory-only application graph. It owns no source index or model.
type Brain struct {
	Workspace *workspace.Workspace
	Catalog   *brain.Catalog
	Owner     brain.Owner
	closeOnce sync.Once
	closeErr  error
}

// ResolveBrainWorkspace locates a stable owner without preparing or migrating
// its derived source index. WithRoot applies just as it does to OpenProject.
func ResolveBrainWorkspace(ctx context.Context, start string) (*workspace.Workspace, error) {
	return workspace.LocateContext(ctx, resolveStart(ctx, start))
}

// OpenBrain opens only the global memory catalog and the current workspace's
// registry identity. In particular, legacy source databases are never opened.
func OpenBrain(ctx context.Context, start string) (*Brain, error) {
	state, err := ResolveBrainWorkspace(ctx, start)
	if err != nil {
		return nil, err
	}
	catalog, err := openBrainCatalog(ctx)
	if err != nil {
		return nil, err
	}
	return &Brain{Workspace: state, Catalog: catalog, Owner: brainOwner(state)}, nil
}

func openBrainCatalog(ctx context.Context) (*brain.Catalog, error) {
	home, err := workspace.BrainHome()
	if err != nil {
		return nil, err
	}
	return brain.Open(ctx, brain.Options{Home: home, Create: true})
}

func brainOwner(state *workspace.Workspace) brain.Owner {
	return brain.Owner{ProjectID: state.ProjectID, WorktreeID: state.WorktreeID}
}

// Access reads session identity at the request boundary, not when Brain opened.
func (b *Brain) Access(ctx context.Context) brain.Access {
	return brain.Access{Current: b.Owner, SessionID: SessionID(ctx), Selection: brain.Selection{Mode: brain.SelectCurrent}, IncludeReusable: true}
}

func (b *Brain) Close() error {
	if b == nil {
		return nil
	}
	b.closeOnce.Do(func() { b.closeErr = b.Catalog.Close() })
	return b.closeErr
}

// WithSession supplies a request's exact session, including an explicitly empty
// session. It never changes process-global environment or another request.
func WithSession(ctx context.Context, sessionID string) context.Context {
	return brain.WithSession(ctx, sessionID)
}

// SessionID resolves an explicit request session before the process fallback.
// Call it for each request/event; do not retain the result in a service graph.
func SessionID(ctx context.Context) string {
	if id, ok := brain.SessionFromContext(ctx); ok {
		return id
	}
	return os.Getenv("PROWL_SESSION_ID")
}
