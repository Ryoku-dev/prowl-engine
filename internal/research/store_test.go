package research

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/neur0map/prowl/internal/brain"
	"github.com/neur0map/prowl/internal/evidence"
	"github.com/neur0map/prowl/internal/knowledge"
	"github.com/neur0map/prowl/internal/learning"
	"github.com/neur0map/prowl/internal/netpolicy"
	"github.com/neur0map/prowl/internal/workspace"
)

type fixtureRegistry struct {
	mu sync.Mutex
	b  brain.Binding
}

func (r *fixtureRegistry) LookupTx(_ context.Context, _ *sql.Tx, o brain.Owner) (brain.Binding, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if o != r.b.Owner {
		return brain.Binding{}, ErrPolicy
	}
	return r.b, nil
}
func (r *fixtureRegistry) SelectTx(ctx context.Context, tx *sql.Tx, o brain.Owner, _ brain.Selection) ([]brain.Binding, error) {
	b, e := r.LookupTx(ctx, tx, o)
	return []brain.Binding{b}, e
}
func (r *fixtureRegistry) change(fn func(*brain.Binding)) { r.mu.Lock(); defer r.mu.Unlock(); fn(&r.b) }

type fixtureClock struct {
	mu    sync.Mutex
	value time.Time
}

func (c *fixtureClock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.value }
func (c *fixtureClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.value = c.value.Add(d)
}

type fixture struct {
	s          *Store
	a          Access
	registry   *fixtureRegistry
	clock      *fixtureClock
	home, root string
}

func newFixture(t *testing.T, retention Retention) *fixture {
	t.Helper()
	home := t.TempDir()
	root := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PROWL_BRAIN_HOME", home)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("PROWL_LEARNING", "on")
	a := Access{Owner: brain.Owner{ProjectID: "fixture-project", WorktreeID: "fixture-worktree"}}
	registry := &fixtureRegistry{b: brain.Binding{Owner: a.Owner, SourceRoot: root, MemoryRoot: filepath.Join(home, "notes"), Available: true, PolicyVersion: 1, Policy: workspace.Policy{MemoryEnabled: true}}}
	clock := &fixtureClock{value: time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)}
	s, err := Open(context.Background(), Options{Home: home, Owner: a.Owner, Registry: registry, Now: clock.now, Retention: retention, Network: netpolicy.Policy{AllowPrivate: true}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return &fixture{s: s, a: a, registry: registry, clock: clock, home: home, root: root}
}
func (f *fixture) request(t *testing.T, ctx context.Context, a Access, uri, text string) PutRequest {
	t.Helper()
	ticket, err := f.s.Begin(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	return PutRequest{Access: a, Ticket: ticket, Source: evidence.Source{Kind: "host", URI: uri}, Raw: []byte(text), Text: text, Provenance: Provenance{Producer: "isolated-fixture", Version: "1"}}
}
func (f *fixture) put(t *testing.T, uri, text string) Record {
	t.Helper()
	r, err := f.s.Put(context.Background(), f.request(t, context.Background(), f.a, uri, text))
	if err != nil {
		t.Fatal(err)
	}
	f.clock.advance(time.Nanosecond)
	return r
}

func TestScopeAndSessionPredicates(t *testing.T) {
	f := newFixture(t, Retention{})
	ctx := brain.WithSession(context.Background(), "session-A")
	a := f.a
	a.SessionID = "session-A"
	req := f.request(t, ctx, a, "https://example.org/session", "session-only nebula")
	r, err := f.s.Put(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		ctx context.Context
		a   Access
	}{{context.Background(), a}, {brain.WithSession(context.Background(), "session-B"), a}, {context.Background(), f.a}, {brain.WithSession(context.Background(), "session-A"), f.a}, {context.Background(), Access{Owner: brain.Owner{ProjectID: "foreign", WorktreeID: "fixture-worktree"}}}}
	for _, c := range cases {
		if _, err = f.s.Get(c.ctx, GetRequest{Access: c.a, ID: r.ID}); err == nil {
			t.Fatal("foreign owner/session could read evidence")
		}
	}
	hits, err := f.s.Search(context.Background(), SearchRequest{Access: f.a, Query: "nebula"})
	if err != nil || len(hits.Hits) != 0 {
		t.Fatalf("project leaked session: %+v %v", hits, err)
	}
	if _, err = f.s.Recover(ctx, WindowRequest{Access: a, ID: r.ID, Representation: "text", Hash: r.TextHash, Limit: 4096}); err != nil {
		t.Fatal(err)
	}
	if _, err = f.s.Promote(ctx, PromoteRequest{Access: a, ID: r.ID}); !errors.Is(err, ErrPolicy) {
		t.Fatalf("session promotion widened scope: %v", err)
	}
}

func TestPolicyRevisionImmediatelyInvalidatesAllPaths(t *testing.T) {
	for _, mode := range []string{"off", "sensitive", "excluded", "revision", "unavailable"} {
		t.Run(mode, func(t *testing.T) {
			f := newFixture(t, Retention{})
			r := f.put(t, "https://example.org/policy", "policy-bound zircon")
			inflight := f.request(t, context.Background(), f.a, "https://example.org/inflight", "late ingress")
			f.registry.change(func(b *brain.Binding) {
				b.PolicyVersion++
				switch mode {
				case "off":
					b.Policy.MemoryEnabled = false
				case "sensitive":
					b.Policy.Sensitive = true
				case "excluded":
					b.Policy.Excluded = true
				case "unavailable":
					b.Available = false
				}
			})
			if _, err := f.s.Get(context.Background(), GetRequest{Access: f.a, ID: r.ID}); err == nil {
				t.Fatal("old-policy get succeeded")
			}
			if result, err := f.s.Search(context.Background(), SearchRequest{Access: f.a, Query: "zircon"}); err == nil && len(result.Hits) > 0 {
				t.Fatal("old-policy search succeeded")
			}
			if _, err := f.s.Recover(context.Background(), WindowRequest{Access: f.a, ID: r.ID, Hash: r.RawHash, Representation: "raw", Limit: 4}); err == nil {
				t.Fatal("old-policy recovery succeeded")
			}
			if _, err := f.s.Put(context.Background(), inflight); err == nil {
				t.Fatal("old-policy ingress succeeded")
			}
			if _, err := f.s.Clear(context.Background(), f.a); err != nil {
				t.Fatalf("privacy deletion denied: %v", err)
			}
		})
	}
}

func TestExactHashesWindowsAndNormalization(t *testing.T) {
	f := newFixture(t, Retention{})
	raw := "first\r\nsecond π\r\n"
	r := f.put(t, "https://example.org/raw", raw)
	if r.RawHash == r.TextHash {
		t.Fatal("raw and normalized evidence collapsed")
	}
	for _, repr := range []string{"raw", "text"} {
		want := raw
		hash := r.RawHash
		if repr == "text" {
			want = strings.ReplaceAll(raw, "\r\n", "\n")
			hash = r.TextHash
		}
		var got []byte
		for offset := 0; offset < len(want); {
			w, err := f.s.Recover(context.Background(), WindowRequest{Access: f.a, ID: r.ID, Representation: repr, Hash: hash, Offset: offset, Limit: 3})
			if err != nil {
				t.Fatal(err)
			}
			got = append(got, w.Data...)
			offset = w.NextOffset
		}
		if string(got) != want {
			t.Fatalf("%s recovery changed bytes", repr)
		}
	}
	if _, err := f.s.Recover(context.Background(), WindowRequest{Access: f.a, ID: r.ID, Representation: "text", Hash: strings.Repeat("0", 64), Limit: 10}); !errors.Is(err, ErrConflict) {
		t.Fatalf("wrong hash accepted: %v", err)
	}
	if _, err := f.s.db.Exec(`UPDATE research_records SET text='corrupted' WHERE id=?`, r.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.Recover(context.Background(), WindowRequest{Access: f.a, ID: r.ID, Representation: "text", Hash: r.TextHash, Limit: 10}); !errors.Is(err, ErrConflict) {
		t.Fatalf("corrupted projection accepted: %v", err)
	}
}

func TestExpiryAndExpiredParentCannotBePromotedOrExtended(t *testing.T) {
	f := newFixture(t, Retention{TTL: time.Minute})
	parent := f.put(t, "https://example.org/parent", "old-parent")
	req := f.request(t, context.Background(), f.a, "https://example.org/child", "late-child")
	req.Parents = []string{parent.ID}
	f.clock.advance(time.Minute)
	if _, err := f.s.Get(context.Background(), GetRequest{Access: f.a, ID: parent.ID}); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := f.s.Put(context.Background(), req); err == nil {
		t.Fatal("expired ticket/parent admitted")
	}
	fresh := f.request(t, context.Background(), f.a, "https://example.org/child", "fresh-child")
	fresh.Parents = []string{parent.ID}
	if _, err := f.s.Put(context.Background(), fresh); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expired parent admitted: %v", err)
	}
	result, err := f.s.Search(context.Background(), SearchRequest{Access: f.a, Query: "parent"})
	if err != nil || len(result.Hits) != 0 {
		t.Fatalf("expired search: %+v %v", result, err)
	}
}

func TestForgetPurgesDescendantsAndBlocksReplay(t *testing.T) {
	f := newFixture(t, Retention{})
	parent := f.put(t, "https://example.org/parent", "unique parent nectar")
	childReq := f.request(t, context.Background(), f.a, "https://example.org/child", "derived child nectar")
	childReq.Parents = []string{parent.ID}
	child, err := f.s.Put(context.Background(), childReq)
	if err != nil {
		t.Fatal(err)
	}
	unrelated := f.put(t, "https://example.org/unrelated", "unrelated durable evidence")
	late := f.request(t, context.Background(), f.a, "https://example.org/late", "new late descendant")
	late.Parents = []string{parent.ID}
	forgotten, err := f.s.Forget(context.Background(), ForgetRequest{Access: f.a, IDs: []string{parent.ID}})
	if err != nil || forgotten.Deleted != 2 || forgotten.Pending {
		t.Fatalf("forget: %+v %v", forgotten, err)
	}
	for _, r := range []Record{parent, child} {
		if _, err = f.s.Get(context.Background(), GetRequest{Access: f.a, ID: r.ID}); !errors.Is(err, ErrNotFound) {
			t.Fatal(err)
		}
	}
	if _, err = f.s.Put(context.Background(), late); !errors.Is(err, ErrNotFound) {
		t.Fatalf("late descendant: %v", err)
	}
	replay := f.request(t, context.Background(), f.a, "https://example.org/parent", "changed source payload")
	if _, err = f.s.Put(context.Background(), replay); !errors.Is(err, ErrBlocked) {
		t.Fatalf("source replay: %v", err)
	}
	replay = f.request(t, context.Background(), f.a, "https://example.org/alternate", "unique parent nectar")
	if _, err = f.s.Put(context.Background(), replay); !errors.Is(err, ErrBlocked) {
		t.Fatalf("content replay: %v", err)
	}
	hits, err := f.s.Search(context.Background(), SearchRequest{Access: f.a, Query: "nectar"})
	if err != nil || len(hits.Hits) != 0 {
		t.Fatalf("FTS projection survived: %v %v", hits, err)
	}
	if _, err = f.s.Get(context.Background(), GetRequest{Access: f.a, ID: unrelated.ID}); err != nil {
		t.Fatal(err)
	}
	var rawRows int
	if err = f.s.db.QueryRow(`SELECT count(*) FROM research_records WHERE id IN (?,?)`, parent.ID, child.ID).Scan(&rawRows); err != nil || rawRows != 0 {
		t.Fatal("raw projection survived")
	}
}

func TestClearInvalidatesEmptyAndPopulatedInflightScopes(t *testing.T) {
	for _, populated := range []bool{false, true} {
		t.Run(fmt.Sprint(populated), func(t *testing.T) {
			f := newFixture(t, Retention{})
			if populated {
				f.put(t, "https://example.org/existing", "existing")
			}
			req := f.request(t, context.Background(), f.a, "https://example.org/inflight", "inflight")
			if _, err := f.s.Clear(context.Background(), f.a); err != nil {
				t.Fatal(err)
			}
			if _, err := f.s.Put(context.Background(), req); !errors.Is(err, ErrBlocked) {
				t.Fatalf("clear lost ingress race: %v", err)
			}
			fresh := f.request(t, context.Background(), f.a, "https://example.org/fresh", "fresh after clear")
			if _, err := f.s.Put(context.Background(), fresh); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestSearchSnippetsAreExactAndBudgeted(t *testing.T) {
	f := newFixture(t, Retention{})
	text := strings.Repeat("préface ", 70) + "cobalt matches here\n" + strings.Repeat("tail ", 70)
	r := f.put(t, "https://example.org/search", text)
	result, err := f.s.Search(context.Background(), SearchRequest{Access: f.a, Query: "cobalt", SnippetBytes: 90})
	if err != nil || len(result.Hits) != 1 {
		t.Fatalf("search: %+v %v", result, err)
	}
	hit := result.Hits[0]
	if hit.Snippet != text[hit.Offset:hit.End] || len(hit.Snippet) > 90 || !strings.Contains(hit.Snippet, "cobalt") || hit.Hash != r.TextHash {
		t.Fatalf("non-recoverable snippet: %+v", hit)
	}
	window, err := f.s.Recover(context.Background(), WindowRequest{Access: f.a, ID: r.ID, Representation: "text", Hash: hit.Hash, Offset: hit.Offset, Limit: hit.End - hit.Offset})
	if err != nil || string(window.Data) != hit.Snippet {
		t.Fatalf("snippet recovery: %v", err)
	}
	if _, err = f.s.Search(context.Background(), SearchRequest{Access: f.a, Query: "cobalt", ResponseBytes: 2}); !errors.Is(err, ErrBudget) {
		t.Fatalf("budget ignored: %v", err)
	}
}

func TestCapacityAndBarrierSaturationStayBounded(t *testing.T) {
	f := newFixture(t, Retention{MaxBytes: 8192, MaxRecordBytes: 4096, MaxRecords: 2, MaxBarriers: 3})
	first := f.put(t, "https://example.org/first", "first bounded payload")
	second := f.put(t, "https://example.org/second", "second bounded payload")
	f.put(t, "https://example.org/third", "third bounded payload")
	if _, err := f.s.Get(context.Background(), GetRequest{Access: f.a, ID: first.ID}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("oldest not evicted: %v", err)
	}
	if _, err := f.s.Forget(context.Background(), ForgetRequest{Access: f.a, IDs: []string{second.ID}}); err != nil {
		t.Fatalf("barrier saturation prevented deletion: %v", err)
	}
	if _, err := f.s.Begin(context.Background(), f.a); !errors.Is(err, ErrBlocked) || !errors.Is(err, ErrCapacity) {
		t.Fatalf("saturated scope admitted unnecessary ingress work: %v", err)
	}
	var count, barriers int
	var used int64
	if err := f.s.db.QueryRow(`SELECT count(*),coalesce(sum(bytes),0) FROM research_records`).Scan(&count, &used); err != nil {
		t.Fatal(err)
	}
	if err := f.s.db.QueryRow(`SELECT count(*) FROM research_barriers`).Scan(&barriers); err != nil {
		t.Fatal(err)
	}
	if count > 2 || used > 8192 || barriers > 3 {
		t.Fatalf("unbounded retention: %d %d %d", count, used, barriers)
	}
}

func TestSourceHashAndSecretIngressRejectedBeforeRetention(t *testing.T) {
	f := newFixture(t, Retention{})
	req := f.request(t, context.Background(), f.a, "https://example.org/hash", "hash mismatch")
	req.Source.SHA256 = strings.Repeat("0", 64)
	if _, err := f.s.Put(context.Background(), req); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	req = f.request(t, context.Background(), f.a, "https://example.org/secret", "ghp_"+strings.Repeat("A", 36))
	if _, err := f.s.Put(context.Background(), req); !errors.Is(err, ErrSecret) {
		t.Fatal(err)
	}
	var count int
	if err := f.s.db.QueryRow(`SELECT count(*) FROM research_records`).Scan(&count); err != nil || count != 0 {
		t.Fatal("rejected ingress retained bytes")
	}
}

func TestPrivateFilesAndWindowsSafeDSN(t *testing.T) {
	f := newFixture(t, Retention{})
	f.put(t, "https://example.org/privacy", "private evidence")
	if runtime.GOOS != "windows" {
		for _, p := range []string{filepath.Join(f.home, "research"), filepath.Join(f.home, "research", "research.db")} {
			info, err := os.Stat(p)
			if err != nil {
				t.Fatal(err)
			}
			if info.Mode().Perm()&0077 != 0 {
				t.Fatalf("non-private state: %s", p)
			}
		}
	}
	dsn := sqliteDSN(`C:\Private Folder\evidence #1.db`, true)
	if strings.Contains(dsn, `\`) || !strings.HasPrefix(dsn, "file:///C:/Private%20Folder/evidence%20%231.db?") {
		t.Fatalf("unsafe Windows DSN: %s", dsn)
	}
}

func TestPromotionRequiresPositiveEvidenceAndCurrentLocalAnchors(t *testing.T) {
	f := newFixture(t, Retention{})
	r := f.put(t, "https://example.org/claim", "external untrusted claim")
	if err := os.WriteFile(filepath.Join(f.root, "local.go"), []byte("package fixture\nconst Value = 42\n"), 0600); err != nil {
		t.Fatal(err)
	}
	hash, err := knowledge.HashRegion([]byte("package fixture\nconst Value = 42\n"), 2, 2)
	if err != nil {
		t.Fatal(err)
	}
	req := PromoteRequest{Access: f.a, ID: r.ID, Summary: "local constant corresponds to observed result", Evidence: PositiveEvidence{Kind: "test-passed", Observation: "isolated host observed expected output", Anchors: []learning.Evidence{{Path: "local.go", LineStart: 2, LineEnd: 2, ContentHash: hash}}}}
	bad := req
	bad.Evidence.Kind = "snippet-claims-success"
	if _, err = f.s.Promote(context.Background(), bad); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unobserved positive promoted: %v", err)
	}
	bad = req
	bad.Evidence.Anchors = []learning.Evidence{{Path: "local.go", LineStart: 2, LineEnd: 2, ContentHash: strings.Repeat("0", 64)}}
	if _, err = f.s.Promote(context.Background(), bad); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale anchor promoted: %v", err)
	}
	f.clock.advance(25 * time.Hour)
	if _, err = f.s.Promote(context.Background(), req); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expired evidence promoted: %v", err)
	}
}
