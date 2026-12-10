package main

import (
	"context"
	"os"

	"github.com/neur0map/prowl/internal/application"
	"github.com/neur0map/prowl/internal/index"
	"github.com/neur0map/prowl/internal/query"
	"github.com/neur0map/prowl/internal/review"
	"github.com/neur0map/prowl/internal/store"
	"github.com/neur0map/prowl/internal/workspace"
)

// Review units and checks use persisted artifacts; freshness is checked by the
// review service against the pinned Git workspace, without rebuilding an index.
func ephemeralReviewRead(ctx context.Context, req request, initial os.FileInfo) (response, error) {
	handle, err := os.Open(req.Root)
	if err != nil {
		return response{}, err
	}
	defer handle.Close()
	identity, err := handle.Stat()
	if err != nil {
		return response{}, err
	}
	if !os.SameFile(identity, initial) {
		return response{}, index.ErrSourcesChanged
	}
	state, path, closeState, err := openEphemeralReviewState(req.ReviewStateKey)
	if err != nil {
		return response{}, err
	}
	defer closeState()
	db, err := store.OpenMemory()
	if err != nil {
		return response{}, err
	}
	defer db.Close()
	project := &application.Project{
		Workspace: &workspace.Workspace{Root: req.Root}, Store: db, Query: query.NewWithAssist(db, nil),
		Review: review.NewService(review.ServiceOptions{Root: req.Root, ExpectedRoot: identity, ReviewStateRoot: path, ReviewStateRootHandle: state, Git: review.ExecGit{WorkspaceRoot: req.Root, WorkspaceHandle: handle}}),
	}
	return queryProject(ctx, project, req)
}
