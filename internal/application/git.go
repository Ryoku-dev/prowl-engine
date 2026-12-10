package application

import (
	"context"
	"github.com/neur0map/prowl/internal/gitstate"
)

// InspectGit honors the embedding host's root without opening a Prowl index or
// changing the process working directory.
func InspectGit(ctx context.Context, start string) (gitstate.Snapshot, error) {
	return gitstate.Inspect(ctx, resolveStart(ctx, start))
}
