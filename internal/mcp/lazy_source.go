package mcp

import (
	"context"
	"fmt"
	"path/filepath"
	"sync"

	"github.com/neur0map/prowl/internal/brain"
	contextpacket "github.com/neur0map/prowl/internal/context"
	"github.com/neur0map/prowl/internal/learning"
)

// The published handler is immutable. Memory/discovery readers never access
// this state, and waiters can leave without waiting for another caller's IO.
type sourceState struct {
	mu      sync.Mutex
	load    SourceLoader
	loading chan struct{}
	ready   *handlers
}

func (h *handlers) sourceServices(ctx context.Context) (*handlers, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if h.source == nil {
		return h, nil
	}
	state := h.source
	for {
		state.mu.Lock()
		if state.ready != nil {
			ready := state.ready
			state.mu.Unlock()
			return ready, nil
		}
		if state.loading != nil {
			done := state.loading
			state.mu.Unlock()
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-done:
			}
			continue
		}
		done := make(chan struct{})
		state.loading = done
		state.mu.Unlock()

		services, err := state.load(ctx)
		if err == nil {
			err = ctx.Err()
		}
		state.mu.Lock()
		if err == nil {
			ready := *h
			ready.source = nil
			ready.q, ready.store = services.Query, services.Store
			ready.context, ready.knowledge = services.Context, services.Knowledge
			ready.capabilities = services.Capabilities
			ready.reindex, ready.doctor, ready.beforeCall = services.Reindex, services.Doctor, services.BeforeCall
			state.ready = &ready
		}
		state.loading = nil
		close(done)
		ready := state.ready
		state.mu.Unlock()
		return ready, err
	}
}

func (h *handlers) sourceForCall(ctx context.Context) (*handlers, error) {
	source, err := h.sourceServices(ctx)
	if err != nil {
		return nil, err
	}
	if source.beforeCall != nil {
		if err := source.beforeCall(ctx); err != nil {
			return nil, err
		}
	}
	return source, nil
}

func qualifiedMemoryIDs(ids []string) bool {
	if len(ids) == 0 {
		return false
	}
	for _, id := range ids {
		if _, err := brain.ParseRef(id); err != nil {
			return false
		}
	}
	return true
}

func memoryOnlyInput(in any) bool {
	switch value := in.(type) {
	case contextGetIn:
		return qualifiedMemoryIDs(value.IDs)
	case batchContextIn:
		if len(value.Requests) == 0 {
			return false
		}
		for _, request := range value.Requests {
			if request.Question != "" || !qualifiedMemoryIDs(request.IDs) {
				return false
			}
		}
		return true
	default:
		return false
	}
}

func (h *handlers) memoryOwner() brain.Owner {
	if h.workspace == nil {
		return brain.Owner{}
	}
	return brain.Owner{ProjectID: h.workspace.ProjectID, WorktreeID: h.workspace.WorktreeID}
}

func (h *handlers) requireBrain() error {
	if h.brain == nil {
		return fmt.Errorf("global memory unavailable; inject the shared brain catalog")
	}
	return nil
}

// Evaluate only the bound workspace's strict learning settings at the request
// boundary. Copy the lightweight service so concurrent requests never mutate
// its exclusion/session state or acquire source services.
func (h *handlers) memoryContextForCall(ctx context.Context) (*contextpacket.Service, error) {
	if h.memoryContext == nil {
		return nil, h.requireBrain()
	}
	path := ""
	if h.workspace != nil && h.workspace.Path != "" {
		path = filepath.Join(h.workspace.Path, "learning.toml")
	}
	config, err := learning.LoadConfigContext(ctx, path)
	if err != nil {
		return nil, err
	}
	service := *h.memoryContext
	service.IgnoreAutomatic = service.IgnoreAutomatic || !config.Enabled
	return &service, nil
}
