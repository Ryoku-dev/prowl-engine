package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"

	"github.com/neur0map/prowl/internal/application"
	"github.com/neur0map/prowl/internal/brain"
	"github.com/neur0map/prowl/internal/capability"
	"github.com/neur0map/prowl/internal/config"
	"github.com/neur0map/prowl/internal/doctor"
	mcpserver "github.com/neur0map/prowl/internal/mcp"
	"github.com/spf13/cobra"
)

// reindexer formats the shared Project refresh operation for MCP and restart.
func reindexer(project *application.Project) func(context.Context) (string, error) {
	return func(ctx context.Context) (string, error) {
		result, err := project.Refresh(ctx)
		if err != nil {
			return "", err
		}
		sum := result.Summary
		msg := fmt.Sprintf("indexed=%d parsed=%d skipped=%d deleted=%d", sum.Indexed, sum.Parsed, sum.Skipped, sum.Deleted)
		if result.EmbeddingError != nil {
			msg += fmt.Sprintf(" embed_error=%q", result.EmbeddingError.Error())
		} else if project.Inferencer != nil {
			msg += fmt.Sprintf(" embedded=%d", result.Embedded)
		}
		return msg, nil
	}
}
func openServeProject(ctx context.Context) (*application.Project, error) {
	return application.OpenProject(ctx, ".", application.Options{EnableAI: true, InferencerProvider: application.DefaultInferencer, VectorProgress: semanticBuildReporter(os.Stderr)})
}

// serveSource owns the deferred source graph and watcher. MCP owns request
// single-flight; this lock prevents shutdown from leaking a late initializer.
type serveSource struct {
	mu      sync.Mutex
	closed  bool
	project *application.Project
	fresh   *freshness
	parent  context.Context
	root    string
	owner   brain.Owner
}

func (s *serveSource) load(ctx context.Context) (mcpserver.SourceServices, error) {
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed {
		return mcpserver.SourceServices{}, context.Canceled
	}
	if s.root == "" {
		return mcpserver.SourceServices{}, fmt.Errorf("unattached directory; use prowl brain projects attach PATH before querying source")
	}
	identity, err := application.ResolveBrainWorkspace(application.WithRoot(ctx, s.root), ".")
	if err != nil {
		return mcpserver.SourceServices{}, err
	}
	if (brain.Owner{ProjectID: identity.ProjectID, WorktreeID: identity.WorktreeID}) != s.owner {
		return mcpserver.SourceServices{}, fmt.Errorf("source owner changed; restart the server for the requested workspace")
	}
	project, err := openServeProject(application.WithRoot(ctx, s.root))
	if err != nil {
		return mcpserver.SourceServices{}, err
	}
	if project.Owner != s.owner {
		project.Close()
		return mcpserver.SourceServices{}, fmt.Errorf("source owner changed during initialization")
	}
	reindex := reindexer(project)
	doctorFn := func(ctx context.Context) (doctor.Report, error) {
		release, err := project.ReadGuard(ctx)
		if err != nil {
			return doctor.Report{}, err
		}
		defer release()
		if err = project.Store.RequirePublishedGeneration(); err != nil {
			return doctor.Report{}, err
		}
		rules, err := config.LoadRules(project.Workspace.Path)
		if err != nil {
			return doctor.Report{}, err
		}
		return doctor.Run(project.Store, rules, doctor.Options{Root: project.Workspace.Root})
	}
	fresh := newFreshness(s.parent, project.Workspace.Root, reindex)
	s.mu.Lock()
	if s.closed || ctx.Err() != nil {
		s.mu.Unlock()
		project.Close()
		if err := ctx.Err(); err != nil {
			return mcpserver.SourceServices{}, err
		}
		return mcpserver.SourceServices{}, context.Canceled
	}
	s.project = project
	s.fresh = fresh
	fresh.start()
	s.mu.Unlock()
	return mcpserver.SourceServices{Query: project.Query, Store: project.Store, Context: project.Context, Knowledge: project.Knowledge, Capabilities: project.Capabilities, Reindex: reindex, Doctor: doctorFn, BeforeCall: fresh.onCall}, nil
}
func (s *serveSource) close() {
	s.mu.Lock()
	s.closed = true
	project, fresh := s.project, s.fresh
	s.project = nil
	s.fresh = nil
	s.mu.Unlock()
	if fresh != nil {
		fresh.stop()
	}
	if project != nil {
		project.Close()
	}
}

// newServeCmd advertises tools and serves memory without opening source state.
func newServeCmd(version string) *cobra.Command {
	var surfaceName string
	var native mcpserver.NativeOptions
	command := &cobra.Command{Use: "serve", Short: "Run the MCP server over stdio (launched by coding agents)", Hidden: true, RunE: func(cmd *cobra.Command, _ []string) error {
		surface, err := mcpserver.ParseSurface(surfaceName)
		if err != nil {
			return err
		}
		requestContext := cmd.Context()
		if cmd.Flags().Changed("session") {
			requestContext = commandSession(cmd)
		}
		cmd.SetContext(requestContext)
		b, err := openCommandBrain(cmd)
		if err != nil {
			return err
		}
		defer b.Close()
		cmd.SetContext(requestContext)
		capabilities, err := capability.BuiltinCatalog()
		if err != nil {
			return err
		}
		source := &serveSource{parent: cmd.Context(), owner: b.Owner}
		if b.Workspace != nil {
			source.root = b.Workspace.Root
		}
		defer source.close()
		srv := mcpserver.NewServerWithOptions(nil, nil, version, nil, nil, nil, mcpserver.ServerOptions{Surface: surface, Workspace: b.Workspace, Brain: b.Catalog, Root: source.root, Capabilities: capabilities, LoadSource: source.load, NativeStart: ".", Native: native})
		if err := mcpserver.Serve(cmd.Context(), srv); err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, context.Canceled) && !strings.Contains(err.Error(), "closing") {
			return err
		}
		return nil
	}}
	command.Flags().StringVar(&surfaceName, "mcp-surface", string(mcpserver.SurfaceLegacy), "MCP tool surface: legacy, core, research, or all")
	command.Flags().String("session", "", "Pin the exact host session, including an explicitly empty session")
	command.Flags().BoolVar(&native.AllowPrivate, "native-allow-private", false, "Authorize explicit research/browser private-network requests (credential endpoints remain denied)")
	command.Flags().BoolVar(&native.AllowStateChanges, "native-allow-state-changes", false, "Authorize explicit typed browser mutations")
	command.Flags().BoolVar(&native.AllowProviderSearch, "native-allow-provider-search", false, "Authorize explicit provider searches; Brave uses the host PROWL_BRAVE_API_KEY")
	command.Flags().BoolVar(&native.AllowLocalRepositories, "native-allow-local", false, "Authorize local repository exploration")
	command.Flags().BoolVar(&native.AllowSSH, "native-allow-ssh", false, "Authorize SSH repository transport")
	command.Flags().BoolVar(&native.AllowIndex, "native-allow-index", false, "Authorize explicit remote semantic indexing")
	command.Flags().StringVar(&native.SearXNGEndpoint, "native-searxng-endpoint", "", "Host-selected SearXNG search endpoint")
	command.Flags().StringVar(&native.ChromiumExecutable, "native-chromium-executable", "", "Host-selected Chromium executable; empty discovers an installed browser")
	command.Flags().StringVar(&native.ObscuraExecutable, "native-obscura-executable", "", "Authorize this explicit Obscura executable; no inherited executable or fallback")
	return command
}
