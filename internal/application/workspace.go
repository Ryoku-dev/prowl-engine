package application

import (
	"context"

	"github.com/neur0map/prowl/internal/workspace"
)

// ResolveWorkspace applies the embedded host's explicit root without changing cwd.
func ResolveWorkspace(ctx context.Context, start string) (*workspace.Workspace, error) {
	return workspace.ResolveContext(ctx, resolveStart(ctx, start))
}
