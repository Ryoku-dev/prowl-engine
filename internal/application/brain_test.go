package application

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/neur0map/prowl/internal/assist"
	"github.com/neur0map/prowl/internal/brain"
	"github.com/neur0map/prowl/internal/config"
	contextpacket "github.com/neur0map/prowl/internal/context"
	"github.com/neur0map/prowl/internal/index"
	"github.com/neur0map/prowl/internal/workspace"
)

func isolateApplicationBrain(t *testing.T) string {
	t.Helper()
	home := filepath.Join(t.TempDir(), "brain")
	t.Setenv("PROWL_BRAIN_HOME", home)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("PROWL_LEARNING", "")
	t.Setenv("PROWL_SESSION_ID", "")
	t.Setenv("PROWL_KNOWLEDGE_MODEL", "")
	return home
}

func zeroInitSource(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.test/lantern\n\ngo 1.25\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	writeSource(t, root, "package sample\n\n// Lantern keeps the beacon ready.\nfunc Lantern() string { return \"ready\" }\n")
	return root
}

func directoryBytes(t *testing.T, root string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		files[rel] = string(data)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func forbidApplicationModels(t *testing.T) {
	t.Helper()
	previous := LoadEmbedder
	LoadEmbedder = func(context.Context) (assist.Embedder, error) {
		t.Fatal("memory-only/deterministic assembly loaded an embedder")
		return nil, errors.New("unexpected model load")
	}
	t.Cleanup(func() { LoadEmbedder = previous })
	t.Setenv("PATH", t.TempDir())
	t.Setenv("PROWL_KNOWLEDGE_MODEL", filepath.Join(t.TempDir(), "missing-model"))
}

func TestZeroInitProjectAssemblyDoesNotWriteSource(t *testing.T) {
	isolateApplicationBrain(t)
	forbidApplicationModels(t)
	root := zeroInitSource(t)
	before := directoryBytes(t, root)
	project, err := OpenProject(WithRoot(context.Background(), root), ".", Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer project.Close()
	if project.Workspace.Root != root || project.Owner.ProjectID == "" || project.Owner.WorktreeID == "" || project.Brain == nil {
		t.Fatalf("missing stable source assembly: %+v", project.Workspace)
	}
	if hits, err := project.Query.FindSymbol("Lantern"); err != nil || len(hits) != 1 {
		t.Fatalf("zero-init symbol query = %+v, %v", hits, err)
	}
	if !reflect.DeepEqual(before, directoryBytes(t, root)) {
		t.Fatal("source bytes changed during zero-init assembly")
	}
	if _, err := os.Lstat(filepath.Join(root, workspace.Dir)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("zero-init created project-local state: %v", err)
	}
}

func TestOpenBrainIsCheapEvenWithUnreadableLegacyDatabase(t *testing.T) {
	isolateApplicationBrain(t)
	forbidApplicationModels(t)
	root := zeroInitSource(t)
	legacy := filepath.Join(root, workspace.Dir)
	if err := os.Mkdir(legacy, 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.AI.Enabled = true
	cfg.AI.KnowledgeModel = filepath.Join(t.TempDir(), "missing-companion")
	if err := config.Save(legacy, cfg); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacy, "index.db"), []byte("not a SQLite database"), 0o600); err != nil {
		t.Fatal(err)
	}
	before := directoryBytes(t, root)
	opened, err := OpenBrain(WithRoot(context.Background(), root), ".")
	if err != nil {
		t.Fatal(err)
	}
	defer opened.Close()
	if opened.Workspace.Root != root {
		t.Fatalf("context root ignored: %q", opened.Workspace.Root)
	}
	if _, err := os.Stat(opened.Workspace.Derived); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("memory-only facade prepared derived index: %v", err)
	}
	if !reflect.DeepEqual(before, directoryBytes(t, root)) {
		t.Fatal("memory-only facade touched legacy/source state")
	}
	if _, err := os.Lstat(filepath.Join(legacy, "index-refresh.lock")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("memory facade attempted legacy migration: %v", err)
	}
}

func TestBrainSessionIsRequestScoped(t *testing.T) {
	isolateApplicationBrain(t)
	opened, err := OpenBrain(WithSession(context.Background(), "assembly"), zeroInitSource(t))
	if err != nil {
		t.Fatal(err)
	}
	defer opened.Close()
	t.Setenv("PROWL_SESSION_ID", "environment")
	for _, item := range []struct {
		ctx  context.Context
		want string
	}{
		{context.Background(), "environment"},
		{WithSession(context.Background(), "request"), "request"},
		{WithSession(context.Background(), ""), ""},
		{brain.WithSession(context.Background(), "shared"), "shared"},
		{brain.WithSession(context.Background(), ""), ""},
	} {
		access := opened.Access(item.ctx)
		if access.SessionID != item.want || access.Current != opened.Owner || access.Selection.Mode != brain.SelectCurrent || !access.IncludeReusable {
			t.Fatalf("request access = %+v, want session %q", access, item.want)
		}
	}
}

func TestBrainFacadePreservesMalformedConfigAndCancellation(t *testing.T) {
	home := isolateApplicationBrain(t)
	root := zeroInitSource(t)
	ctx, cancel := context.WithCancel(WithRoot(context.Background(), root))
	cancel()
	if opened, err := OpenBrain(ctx, "."); opened != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled open = %+v, %v", opened, err)
	}
	if _, err := os.Stat(home); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("canceled facade created storage: %v", err)
	}
	legacy := filepath.Join(root, workspace.Dir)
	if err := os.Mkdir(legacy, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(legacy, "config.toml")
	if err := os.WriteFile(path, []byte("[ai\nenabled=true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, open := range []func() error{
		func() error {
			opened, err := OpenBrain(WithRoot(context.Background(), root), ".")
			if opened != nil {
				opened.Close()
			}
			return err
		},
		func() error {
			opened, err := OpenProject(WithRoot(context.Background(), root), ".", Options{})
			if opened != nil {
				opened.Close()
			}
			return err
		},
	} {
		err := open()
		if err == nil || !strings.Contains(err.Error(), "load project config") || !strings.Contains(err.Error(), "line") {
			t.Fatalf("malformed config context lost: %v", err)
		}
	}
}

func TestAutomaticQueryObservesCurrentRequestAndStableEvent(t *testing.T) {
	isolateApplicationBrain(t)
	root := zeroInitSource(t)
	assembly, cancel := context.WithCancel(WithSession(context.Background(), "assembly-session"))
	project, err := OpenProject(assembly, root, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer project.Close()
	cancel()
	request := contextpacket.Request{Question: "Lantern", Mode: contextpacket.ModeStandard, BudgetTokens: 2000}
	ctx := WithSession(context.Background(), "request-session")
	var packet contextpacket.Packet
	for range 2 {
		packet, err = project.Context.SearchContext(ctx, request)
		if err != nil {
			t.Fatal(err)
		}
	}
	// A redelivery of the same emitted packet is not another observation.
	project.Context.OnSearch(ctx, request, packet)
	access := brain.Access{Current: project.Owner, SessionID: "request-session"}
	recalled, err := project.Brain.Recall(ctx, brain.RecallRequest{Access: access, Query: "Lantern", Limit: 8, IncludeStale: true})
	if err != nil {
		t.Fatal(err)
	}
	var found *brain.Memory
	for i := range recalled.Memories {
		if recalled.Memories[i].Record != nil && recalled.Memories[i].Record.Kind == "query" {
			found = &recalled.Memories[i]
			break
		}
	}
	if found == nil || found.Record.Observations != 2 || found.Record.Session != "request-session" || found.Ref.Owner != project.Owner || found.Origin.Root != root {
		t.Fatalf("query observation lost request identity or replay safety: %+v", recalled)
	}
	sourceEvidence := false
	for _, evidence := range found.Evidence {
		if evidence.Origin.Owner != project.Owner || evidence.Origin.Root != root {
			t.Fatalf("query evidence lost originating owner: %+v", evidence)
		}
		sourceEvidence = sourceEvidence || evidence.Anchor.Path == "sample.go"
	}
	if !sourceEvidence {
		t.Fatalf("query evidence lost source anchor: %+v", found)
	}
	canceled, stop := context.WithCancel(ctx)
	stop()
	if _, err := project.Context.SearchContext(canceled, request); !errors.Is(err, context.Canceled) {
		t.Fatalf("query ignored request cancellation: %v", err)
	}
	other, err := OpenProject(context.Background(), zeroInitSource(t), Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	foreign, err := other.Brain.Recall(ctx, brain.RecallRequest{Access: brain.Access{Current: other.Owner, SessionID: "request-session"}, Query: "Lantern", Limit: 8, IncludeStale: true})
	if err != nil || len(foreign.Memories) != 0 {
		t.Fatalf("automatic query crossed source owners: %+v, %v", foreign, err)
	}
	// An assembled graph cannot observe source evidence from a replacement root.
	before := directoryBytes(t, project.Workspace.Memory)
	if err := os.Rename(root, root+"-original"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root + "-original") })
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	writeSource(t, root, "package sample\nfunc Replaced() {}\n")
	packet.TraceID = "replacement-event"
	project.Context.OnSearch(ctx, contextpacket.Request{Question: "ReplacementNovel"}, packet)
	if _, err := project.Query.FindSymbol("Lantern"); !errors.Is(err, index.ErrSourcesChanged) {
		t.Fatalf("query read guard accepted replacement root: %v", err)
	}
	if _, err := project.Context.SearchContext(ctx, request); !errors.Is(err, index.ErrSourcesChanged) {
		t.Fatalf("context read guard accepted replacement root: %v", err)
	}
	if _, err := project.Refresh(ctx); !errors.Is(err, index.ErrSourcesChanged) {
		t.Fatalf("refresh rebound replacement root: %v", err)
	}
	if !reflect.DeepEqual(before, directoryBytes(t, project.Workspace.Memory)) {
		t.Fatal("source replacement created an automatic memory")
	}
}

func TestManagedProjectKeepsHostStateAndIgnoresItAtRuntime(t *testing.T) {
	isolateApplicationBrain(t)
	root := zeroInitSource(t)
	legacy := filepath.Join(root, workspace.Dir)
	if err := os.Mkdir(legacy, 0o700); err != nil {
		t.Fatal(err)
	}
	sourceConfig := config.Default()
	sourceConfig.AI.Provider, sourceConfig.AI.AgentCommand = "agent", "must-not-launch"
	if err := config.Save(legacy, sourceConfig); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacy, "index.db"), []byte("host override must not migrate this database"), 0o600); err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(root, "host-state")
	if err := os.Mkdir(state, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(state, "generated.go"), []byte("package generated\nfunc MustNotIndexHostState() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Ignore = []string{"user-ignore/"}
	cfg.AI.KnowledgeModel = filepath.Join(t.TempDir(), "must-not-open-host-companion")
	if err := config.Save(state, cfg); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(state, "config.toml")
	before, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	project, err := OpenManagedProject(context.Background(), root, state)
	if err != nil {
		t.Fatal(err)
	}
	defer project.Close()
	identity, err := ResolveBrainWorkspace(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	if project.Workspace.DB != filepath.Join(state, "index.db") || project.Workspace.Path != state || project.Workspace.Derived != state || project.Owner != brainOwner(identity) {
		t.Fatalf("host state override or source identity lost: %+v", project.Workspace)
	}
	if project.Config.AI != config.Default().AI {
		t.Fatal("managed assembly loaded host config instead of explicit defaults")
	}
	if hits, err := project.Query.FindSymbol("MustNotIndexHostState"); err != nil || len(hits) != 0 {
		t.Fatalf("host state recursively indexed: %+v, %v", hits, err)
	}
	if hits, err := project.Query.FindSymbol("Lantern"); err != nil || len(hits) != 1 {
		t.Fatalf("source query = %+v, %v", hits, err)
	}
	after, err := os.ReadFile(configPath)
	if err != nil || string(after) != string(before) {
		t.Fatalf("runtime ignore rewrote user config: %v", err)
	}
}

func TestImplicitSourceEmbeddingIsIncremental(t *testing.T) {
	isolateApplicationBrain(t)
	root := zeroInitSource(t)
	for i := range 260 {
		name := fmt.Sprintf("part-%03d.go", i)
		body := fmt.Sprintf("package sample\nfunc IndexedPart%03d() int { return %d }\n", i, i)
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	inferencer := &recordingInferencer{}
	project, err := OpenProject(context.Background(), root, Options{EnableAI: true, InferencerProvider: func(context.Context, config.Config) assist.Inferencer { return inferencer }})
	if err != nil {
		t.Fatal(err)
	}
	defer project.Close()
	if project.InitialRefresh.EmbeddingError != nil {
		t.Fatal(project.InitialRefresh.EmbeddingError)
	}
	remaining, err := project.Store.CountChunksWithoutVectors()
	if err != nil || remaining == 0 {
		t.Fatalf("implicit assembly drained entire embedding backlog: %d, %v", remaining, err)
	}
	if hits, err := project.Query.FindSymbol("IndexedPart259"); err != nil || len(hits) != 1 {
		t.Fatalf("incremental embedding hid structural results: %+v, %v", hits, err)
	}
	if _, err := project.BuildSemanticIndex(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if remaining, err := project.Store.CountChunksWithoutVectors(); err != nil || remaining != 0 {
		t.Fatalf("explicit embedding did not resume backlog: %d, %v", remaining, err)
	}
}

func TestDisabledLearningDoesNotObserveAutomaticQueries(t *testing.T) {
	root := newProjectFixture(t, config.Default())
	if err := os.WriteFile(filepath.Join(root, workspace.Dir, "learning.toml"), []byte("enabled = false\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	project, err := OpenProject(context.Background(), root, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer project.Close()
	for range 2 {
		if _, err := project.Context.SearchContext(context.Background(), contextpacket.Request{Question: "OriginalSymbol", BudgetTokens: 2000}); err != nil {
			t.Fatal(err)
		}
	}
	result, err := project.Brain.Recall(context.Background(), brain.RecallRequest{Access: brain.Access{Current: project.Owner}, Query: "OriginalSymbol", IncludeStale: true})
	if err != nil || len(result.Memories) != 0 {
		t.Fatalf("disabled queries entered global memory: %+v, %v", result, err)
	}
}
