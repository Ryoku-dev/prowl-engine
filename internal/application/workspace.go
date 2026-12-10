package application

import (
	"context"
	"path/filepath"
	"strings"

	"github.com/neur0map/prowl/internal/workspace"
)

// ResolveWorkspace applies the embedded host's explicit root without changing cwd.
func ResolveWorkspace(ctx context.Context, start string) (*workspace.Workspace, error) {
	return workspace.ResolveContext(ctx, resolveStart(ctx, start))
}

// runtimeIgnores excludes application-owned state when a host deliberately puts
// it beneath the source root. The user's canonical config remains untouched.
func runtimeIgnores(state *workspace.Workspace, configured []string, reviewRoot string) ([]string, error) {
	home, err := workspace.BrainHome()
	if err != nil {
		return nil, err
	}
	patterns := configured
	for _, path := range []string{home, state.Path, state.Derived, state.Knowledge, state.Proposals, state.Cache, state.Logs, state.Memory, reviewRoot} {
		if path == "" {
			continue
		}
		rel, err := filepath.Rel(state.Root, path)
		if err != nil {
			return nil, err
		}
		if rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
			continue
		}
		pattern := "/" + filepath.ToSlash(rel) + "/"
		if !containsIgnore(patterns[len(configured):], pattern) {
			if len(patterns) == len(configured) {
				patterns = append([]string(nil), configured...)
			}
			patterns = append(patterns, pattern)
		}
	}
	return patterns, nil
}

func containsIgnore(patterns []string, pattern string) bool {
	for _, existing := range patterns {
		if existing == pattern {
			return true
		}
	}
	return false
}
