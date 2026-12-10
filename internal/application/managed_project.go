package application

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/neur0map/prowl/internal/assist"
	"github.com/neur0map/prowl/internal/config"
	"github.com/neur0map/prowl/internal/embed"
	"github.com/neur0map/prowl/internal/index"
	"github.com/neur0map/prowl/internal/knowledge"
	"github.com/neur0map/prowl/internal/knowledge/okfv01"
	"github.com/neur0map/prowl/internal/store"
	"github.com/neur0map/prowl/internal/workspace"
)

// RefreshManagedProject brings a retained project's index up to date.
func (p *Project) RefreshManagedProject(ctx context.Context) error {
	if err := p.refreshExistingKnowledge(ctx); err != nil {
		return err
	}
	result, err := p.ensureFresh(ctx)
	if err != nil {
		return err
	}
	if result.EmbeddingError != nil {
		return fmt.Errorf("code potion indexing: %w", result.EmbeddingError)
	}
	return nil
}

func (p *Project) refreshExistingKnowledge(ctx context.Context) error {
	legacy, err := workspace.ResolveContext(ctx, p.Workspace.Root)
	if err != nil && !errors.Is(err, workspace.ErrNotFound) {
		return err
	}
	p.Context.AdditionalKnowledge = nil
	if legacy == nil || legacy.Root != p.Workspace.Root || legacy.Knowledge == p.Workspace.Knowledge {
		return nil
	}
	workspaceInfo, workspaceErr := os.Lstat(legacy.Path)
	knowledgeInfo, knowledgeErr := os.Lstat(legacy.Knowledge)
	if workspaceErr != nil && !errors.Is(workspaceErr, os.ErrNotExist) {
		return workspaceErr
	}
	if knowledgeErr != nil && !errors.Is(knowledgeErr, os.ErrNotExist) {
		return knowledgeErr
	}
	if workspaceErr == nil && workspaceInfo.IsDir() && knowledgeErr == nil && knowledgeInfo.IsDir() {
		p.Context.AdditionalKnowledge = append(p.Context.AdditionalKnowledge, knowledge.NewRepository(legacy.Knowledge, okfv01.Codec{}))
	}
	return nil
}

// managedVectorBudget keeps each host request well inside its timeout. Embedding
// a large repository takes tens of minutes on some machines, and a request that
// tries to drain it is killed before it answers; the worker drains the rest
// between requests, and lexical ranking covers chunks without a vector.
var managedVectorBudget = index.VectorBudget{MaxDuration: 10 * time.Second}

// OpenManagedProject keeps index and knowledge state under the host's state directory.
func OpenManagedProject(ctx context.Context, root, state string) (*Project, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	state, err = filepath.Abs(state)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(root)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("project root is not a directory")
	}
	if err := os.MkdirAll(state, 0o700); err != nil {
		return nil, err
	}
	model, err := embed.Load()
	if err != nil {
		return nil, err
	}
	w := &workspace.Workspace{Root: root, Path: state, Derived: state,
		DB: filepath.Join(state, "index.db"), Knowledge: filepath.Join(state, "knowledge"),
		Proposals: filepath.Join(state, "proposals"), Cache: filepath.Join(state, "cache"), Logs: filepath.Join(state, "logs")}
	project, err := assembleProject(ctx, root, Options{EnableAI: true, VectorBudget: managedVectorBudget, ReviewStateRoot: filepath.Join(state, "review"), InferencerProvider: func(context.Context, config.Config) assist.Inferencer {
		return assist.Composite{Emb: model}
	}}, func(context.Context, string) (*workspace.Workspace, error) { return w, nil },
		func(context.Context, string) (config.Config, error) { return config.Default(), nil },
		func(_ context.Context, path string) (*store.Store, error) { return store.Open(path) })
	if err != nil {
		return nil, err
	}
	if err := project.refreshExistingKnowledge(ctx); err != nil {
		_ = project.Close()
		return nil, err
	}
	project.InitialRefresh, err = project.ensureFresh(ctx)
	if err != nil {
		_ = project.Close()
		return nil, err
	}
	if project.InitialRefresh.EmbeddingError != nil {
		_ = project.Close()
		return nil, fmt.Errorf("code potion indexing: %w", project.InitialRefresh.EmbeddingError)
	}
	return project, nil
}
