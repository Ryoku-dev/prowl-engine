package application

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/neur0map/prowl/internal/config"
	contextpacket "github.com/neur0map/prowl/internal/context"
	"github.com/neur0map/prowl/internal/embed"
	"github.com/neur0map/prowl/internal/evidence"
	"github.com/neur0map/prowl/internal/netpolicy"
	"github.com/neur0map/prowl/internal/research"
	"github.com/neur0map/prowl/internal/workspace"
)

func cacheContextFixture(t *testing.T) (string, *workspace.Workspace) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("PROWL_MODEL_CACHE_DIR", "")
	t.Setenv("PROWL_MODEL_CACHE_KEY_FILE", "")
	root := newProjectFixture(t, config.Default())
	state, err := ResolveBrainWorkspace(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	return root, state
}

func TestCachedResearchAdapterScopeUTF8AndNoStartup(t *testing.T) {
	root, state := cacheContextFixture(t)
	forbidApplicationModels(t)
	ctx := WithSession(context.Background(), "one")
	adapter := cachedResearch{start: root}
	if hits, _, err := adapter.Search(ctx, "nebula", 4); err != nil || len(hits) != 0 {
		t.Fatalf("missing research: %v %v", hits, err)
	}
	home, err := workspace.BrainHome()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(home, "research")); !os.IsNotExist(err) {
		t.Fatalf("context created empty research store: %v", err)
	}
	s, access, err := OpenResearch(ctx, root, netpolicy.Policy{})
	if err != nil {
		t.Fatal(err)
	}
	ticket, err := s.Begin(ctx, access)
	if err != nil {
		t.Fatal(err)
	}
	text := strings.Repeat("界", 1500) + " nebula"
	record, err := s.Put(ctx, research.PutRequest{Access: access, Ticket: ticket, Source: evidence.Source{Kind: "host", URI: "https://example.org/nebula"}, Raw: []byte(text), Text: text, Title: "nebula", Provenance: research.Provenance{Producer: "fixture", Version: "1"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	for _, question := range []string{"!!!", strings.Repeat("x", 4097), strings.Repeat("term ", 40)} {
		if _, _, err := adapter.Search(ctx, question, 4); err != nil {
			t.Fatalf("optional research broke source query %q: %v", question[:min(10, len(question))], err)
		}
	}
	hit, ok, err := adapter.Get(ctx, record.Ref)
	if err != nil || !ok {
		t.Fatalf("qualified recovery failed: %v %v", ok, err)
	}
	if !utf8.ValidString(hit.Snippet) || hit.Snippet != text[hit.Offset:hit.End] || hit.Hash != record.TextHash || hit.End != 4095 {
		t.Fatalf("nonexact UTF8 window: %+v", hit)
	}
	if _, ok, err := adapter.Get(WithSession(ctx, "two"), record.Ref); err != nil || ok {
		t.Fatalf("session broadened: %v %v", ok, err)
	}
	service := contextpacket.Service{Research: adapter, MemorySession: SessionID}
	packet, err := service.GetContext(ctx, contextpacket.Request{IDs: []string{record.Ref}, BudgetBytes: 8192, Mode: contextpacket.ModeFull})
	if err != nil || len(packet.Items) != 1 || packet.Items[0].Kind != "research" {
		t.Fatalf("context recovery failed: %+v %v", packet, err)
	}
	if err := workspace.SetPolicyContext(ctx, state.ProjectID, workspace.Policy{MemoryEnabled: true, Sensitive: true}); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := adapter.Get(ctx, record.Ref); err != nil || ok {
		t.Fatalf("privacy revocation leaked research: %v %v", ok, err)
	}
	if _, err := os.Stat(state.DB); !os.IsNotExist(err) {
		t.Fatalf("research adapter initialized source database: %v", err)
	}
}

func TestOwnerModelProfilesBoundedScopedAndPolicyGated(t *testing.T) {
	root, state := cacheContextFixture(t)
	ctx := WithSession(context.Background(), "one")
	profiles, err := newModelProfiles(ctx, state)
	if err != nil {
		t.Fatal(err)
	}
	defer profiles.close()
	base, err := embed.Load()
	if err != nil {
		t.Fatal(err)
	}
	model := profiles.wrap(base)
	if _, err := model.Embed(ctx, []string{"lantern"}); err != nil {
		t.Fatal(err)
	}
	status, err := ManageModelCache(ctx, root, false)
	if err != nil || status.Profiles != 1 || status.Vectors != 1 || status.DiskConfigured {
		t.Fatalf("bad owner stats: %+v %v", status, err)
	}
	other := WithSession(ctx, "two")
	if _, err := model.Embed(other, []string{"lantern"}); err != nil {
		t.Fatal(err)
	}
	if _, err := ManageModelCache(ctx, root, true); err != nil {
		t.Fatal(err)
	}
	sibling, err := ManageModelCache(other, root, false)
	if err != nil || sibling.Vectors != 1 {
		t.Fatalf("clear crossed session: %+v %v", sibling, err)
	}
	t.Setenv("PROWL_LEARNING", "off")
	if _, err := model.Embed(ctx, []string{"private disabled request"}); err != nil {
		t.Fatal(err)
	}
	status, err = ManageModelCache(ctx, root, false)
	if err != nil || status.Vectors != 0 || status.Tokens != 0 {
		t.Fatalf("disabled retention cached inputs: %+v %v", status, err)
	}
	for i := range 18 {
		if _, err := model.Embed(WithSession(ctx, fmt.Sprintf("bounded-%d", i)), []string{"bounded"}); err != nil {
			t.Fatal(err)
		}
	}
	if len(profiles.profiles) > 16 {
		t.Fatalf("unbounded owner profiles: %d", len(profiles.profiles))
	}
	if _, err := os.Stat(state.DB); !os.IsNotExist(err) {
		t.Fatalf("cache management initialized source database: %v", err)
	}
}

func TestOwnerModelDiskClearKeepsSiblingSession(t *testing.T) {
	root, state := cacheContextFixture(t)
	options := ModelCacheOptions{Directory: filepath.Join(t.TempDir(), "cache"), Key: []byte(strings.Repeat("k", 32))}
	ctx := WithModelCache(WithSession(context.Background(), "one"), options)
	profiles, err := newModelProfiles(ctx, state)
	if err != nil {
		t.Fatal(err)
	}
	defer profiles.close()
	base, err := embed.Load()
	if err != nil {
		t.Fatal(err)
	}
	model := profiles.wrap(base)
	if _, err := model.Embed(ctx, []string{"private lantern"}); err != nil {
		t.Fatal(err)
	}
	other := WithSession(ctx, "two")
	if _, err := model.Embed(other, []string{"private sibling"}); err != nil {
		t.Fatal(err)
	}
	paths, err := filepath.Glob(filepath.Join(options.Directory, "*", "*.cache"))
	if err != nil || len(paths) != 2 {
		t.Fatalf("encrypted persistence unavailable: %v %v", paths, err)
	}
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), "private") {
			t.Fatal("plaintext persisted in vector disk")
		}
	}
	if _, err := ManageModelCache(ctx, root, true); err != nil {
		t.Fatal(err)
	}
	paths, err = filepath.Glob(filepath.Join(options.Directory, "*", "*.cache"))
	if err != nil || len(paths) != 1 {
		t.Fatalf("clear erased sibling or retained target: %v %v", paths, err)
	}
	if _, err := model.Embed(other, []string{"private sibling"}); err != nil {
		t.Fatal(err)
	}
	status, err := ManageModelCache(other, root, false)
	if err != nil || status.Vectors != 1 || !status.DiskConfigured {
		t.Fatalf("sibling cache changed: %+v %v", status, err)
	}
	// A policy revision cannot authenticate an older encrypted profile.
	if err := workspace.SetPolicyContext(ctx, state.ProjectID, workspace.Policy{MemoryEnabled: true, ShareReusable: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := model.Embed(other, []string{"private sibling"}); err != nil {
		t.Fatal(err)
	}
	status, err = ManageModelCache(other, root, false)
	if err != nil || status.Tokens == 0 {
		t.Fatalf("old policy disk entry reused: %+v %v", status, err)
	}
}

func TestModelCacheKeyOptInAndPrivateFile(t *testing.T) {
	_, _ = cacheContextFixture(t)
	key := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(key, []byte(strings.Repeat("k", 32)), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(key, 0644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PROWL_MODEL_CACHE_DIR", t.TempDir())
	t.Setenv("PROWL_MODEL_CACHE_KEY_FILE", key)
	if _, err := modelCacheOptions(context.Background()); err == nil {
		t.Fatal("accepted public key file")
	}
	if err := os.Chmod(key, 0600); err != nil {
		t.Fatal(err)
	}
	options, err := modelCacheOptions(context.Background())
	if err != nil || len(options.Key) != 32 {
		t.Fatalf("explicit private key rejected: %v", err)
	}
	link := filepath.Join(t.TempDir(), "linked-key")
	if err := os.Symlink(key, link); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PROWL_MODEL_CACHE_KEY_FILE", link)
	if _, err := modelCacheOptions(context.Background()); err == nil {
		t.Fatal("accepted symlink key")
	}
}
