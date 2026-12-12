package research

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/neur0map/prowl/internal/brain"
	"github.com/neur0map/prowl/internal/netpolicy"
)

func TestConditionalFetchRetainsExactBytesAndActualTimes(t *testing.T) {
	f := newFixture(t, Retention{})
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Header.Get("If-None-Match") == `"fixture-v1"` {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("ETag", `"fixture-v1"`)
		fmt.Fprint(w, "<html><head><title>Scoped example</title></head><body><main><h1>Cobalt evidence</h1><p>This retained document has deterministic source bytes and a normalized excerpt.</p></main></body></html>")
	}))
	defer server.Close()
	first, err := f.s.Fetch(context.Background(), FetchRequest{Access: f.a, URL: server.URL + "/page"})
	if err != nil {
		t.Fatal(err)
	}
	if first.NotModified || first.Record.RawHash == first.Record.TextHash || first.Record.Source.Trust != ExternalTrust {
		t.Fatalf("fetch lost raw/normalized provenance: %+v", first)
	}
	f.clock.advance(time.Second)
	second, err := f.s.Fetch(context.Background(), FetchRequest{Access: f.a, URL: server.URL + "/page"})
	if err != nil {
		t.Fatal(err)
	}
	if !second.NotModified || second.Record.ID != first.Record.ID || !second.Record.FetchedAt.Equal(first.Record.FetchedAt) || !second.Record.CheckedAt.After(first.Record.CheckedAt) || requests.Load() != 2 {
		t.Fatalf("bad 304 recovery: %+v", second)
	}
	raw, err := f.s.Recover(context.Background(), WindowRequest{Access: f.a, ID: first.Record.ID, Representation: "raw", Hash: first.Record.RawHash, Limit: 4096})
	if err != nil || !strings.Contains(string(raw.Data), "<main>") {
		t.Fatalf("raw not retained: %v", err)
	}
}

func Test304WithoutRetainedValidatorFails(t *testing.T) {
	f := newFixture(t, Retention{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNotModified) }))
	defer server.Close()
	if _, err := f.s.Fetch(context.Background(), FetchRequest{Access: f.a, URL: server.URL}); err == nil {
		t.Fatal("304 fabricated missing evidence")
	}
}

func TestFetchOversizeStatusAndUnsupportedContentAreNotRetained(t *testing.T) {
	for _, mode := range []string{"oversize", "status", "binary"} {
		t.Run(mode, func(t *testing.T) {
			f := newFixture(t, Retention{})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				switch mode {
				case "status":
					w.WriteHeader(503)
					fmt.Fprint(w, "private error payload")
				case "binary":
					w.Header().Set("Content-Type", "image/png")
					w.Write([]byte{0, 1, 2, 3})
				default:
					w.Header().Set("Content-Type", "text/plain")
					fmt.Fprint(w, strings.Repeat("a", 100))
				}
			}))
			defer server.Close()
			if _, err := f.s.Fetch(context.Background(), FetchRequest{Access: f.a, URL: server.URL, MaxBytes: 32}); err == nil {
				t.Fatal("bad HTTP response retained")
			}
			var n int
			if err := f.s.db.QueryRow(`SELECT count(*) FROM research_records`).Scan(&n); err != nil || n != 0 {
				t.Fatal("failed fetch persisted content")
			}
		})
	}
}

func TestInflightFetchCannotCrossClearOrPolicyTransition(t *testing.T) {
	for _, transition := range []string{"clear", "sensitive", "revision"} {
		t.Run(transition, func(t *testing.T) {
			f := newFixture(t, Retention{})
			entered := make(chan struct{})
			release := make(chan struct{})
			var once sync.Once
			unblock := func() { once.Do(func() { close(release) }) }
			defer unblock()
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				close(entered)
				<-release
				w.Header().Set("Content-Type", "text/plain")
				fmt.Fprint(w, "late network evidence")
			}))
			defer server.Close()
			defer unblock()
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			done := make(chan error, 1)
			go func() { _, err := f.s.Fetch(ctx, FetchRequest{Access: f.a, URL: server.URL}); done <- err }()
			select {
			case <-entered:
			case <-ctx.Done():
				t.Fatal("fixture request never entered")
			}
			switch transition {
			case "clear":
				if _, err := f.s.Clear(context.Background(), f.a); err != nil {
					t.Fatal(err)
				}
			case "sensitive":
				f.registry.change(func(b *brain.Binding) { b.Policy.Sensitive = true; b.PolicyVersion++ })
			case "revision":
				f.registry.change(func(b *brain.Binding) { b.PolicyVersion++ })
			}
			unblock()
			select {
			case err := <-done:
				if err == nil {
					t.Fatal("late fetch bypassed transition")
				}
			case <-ctx.Done():
				t.Fatal("in-flight fetch did not finish")
			}
			var n int
			if err := f.s.db.QueryRow(`SELECT count(*) FROM research_records`).Scan(&n); err != nil || n != 0 {
				t.Fatal("late fetch persisted content")
			}
		})
	}
}

type hostProvider struct {
	calls   int
	results []ProviderResult
	err     error
}

func (p *hostProvider) Name() string { return "explicit-host" }
func (p *hostProvider) Search(_ context.Context, _ ProviderQuery) ([]ProviderResult, error) {
	p.calls++
	return p.results, p.err
}

func TestExplicitQueriesRejectSecretsPathsAndSourceBeforeProvider(t *testing.T) {
	f := newFixture(t, Retention{})
	provider := &hostProvider{}
	for _, query := range []ProviderQuery{
		{Query: "public documentation"},
		{Explicit: true, Query: "ghp_" + strings.Repeat("A", 36)},
		{Explicit: true, Query: "password=real-private-value"},
		{Explicit: true, Query: "Authorization: Bearer fixture-private-value"},
		{Explicit: true, Query: "/home/private/source.go"},
		{Explicit: true, Query: `C:\private\source.go`},
		{Explicit: true, Query: "internal/auth/token.go"},
		{Explicit: true, Query: "func verify() { return true; }"},
		{Explicit: true, Query: "public docs\nprivate source"},
	} {
		if _, err := f.s.ProviderSearch(context.Background(), ProviderSearchRequest{Access: f.a, Provider: provider, Query: query}); err == nil {
			t.Fatalf("unsafe query accepted: %q", query.Query)
		}
	}
	if provider.calls != 0 {
		t.Fatal("rejected query reached provider")
	}
	provider.results = []ProviderResult{{URL: "https://example.org/search", Title: "Host snippet", Snippet: "unverified cobalt summary"}}
	records, err := f.s.ProviderSearch(context.Background(), ProviderSearchRequest{Access: f.a, Provider: provider, Query: ProviderQuery{Explicit: true, Query: "public cobalt documentation"}})
	if err != nil || len(records) != 1 || records[0].Source.Kind != "search-snippet" || records[0].Trust != ExternalTrust {
		t.Fatalf("explicit query: %+v %v", records, err)
	}
	if provider.calls != 1 {
		t.Fatal("implicit provider call")
	}
}

func TestHostResultIngressRequiresLiveCapturedTicket(t *testing.T) {
	f := newFixture(t, Retention{})
	ticket, err := f.s.Begin(context.Background(), f.a)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.s.Clear(context.Background(), f.a); err != nil {
		t.Fatal(err)
	}
	_, err = f.s.IngestResults(context.Background(), IngestResultsRequest{Access: f.a, Ticket: ticket, Provider: "omp", Results: []ProviderResult{{URL: "https://example.org/result", Title: "result", Snippet: "host-provided"}}})
	if !errors.Is(err, ErrBlocked) {
		t.Fatalf("host replay ignored clear: %v", err)
	}
}

func TestExplicitHTTPProvidersAndSafeFailureSurfaces(t *testing.T) {
	for _, providerName := range []string{"brave", "searxng"} {
		for _, mode := range []string{"success", "http-error", "oversize", "malformed"} {
			t.Run(providerName+"/"+mode, func(t *testing.T) {
				key := "isolated-fixture-key"
				var calls atomic.Int32
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					calls.Add(1)
					if r.URL.Query().Get("q") != "public documentation" {
						t.Error("explicit query changed")
					}
					if providerName == "brave" && r.Header.Get("X-Subscription-Token") != key {
						t.Error("missing explicit API key")
					}
					if providerName == "searxng" && r.URL.Query().Get("format") != "json" {
						t.Error("missing SearXNG JSON format")
					}
					w.Header().Set("Content-Type", "application/json")
					switch mode {
					case "http-error":
						w.WriteHeader(429)
						fmt.Fprint(w, key+" private provider error")
					case "oversize":
						fmt.Fprint(w, strings.Repeat("x", 2048))
					case "malformed":
						fmt.Fprint(w, "{not JSON}")
					default:
						if providerName == "brave" {
							fmt.Fprint(w, `{"web":{"results":[{"url":"https://example.org/result","title":"public title","description":"unverified description"}]}}`)
						} else {
							fmt.Fprint(w, `{"results":[{"url":"https://example.org/result","title":"public title","content":"unverified content"}]}`)
						}
					}
				}))
				defer server.Close()
				var p Provider
				var err error
				policy := netpolicy.Policy{AllowPrivate: true}
				if providerName == "brave" {
					p, err = NewBrave(BraveOptions{APIKey: key, Endpoint: server.URL + "/search", Network: policy, MaxBytes: 512})
				} else {
					p, err = NewSearXNG(SearXNGOptions{Endpoint: server.URL + "/search", Network: policy, MaxBytes: 512})
				}
				if err != nil {
					t.Fatal(err)
				}
				results, err := p.Search(context.Background(), ProviderQuery{Explicit: true, Query: "public documentation", Limit: 2})
				if mode == "success" {
					if err != nil || len(results) != 1 {
						t.Fatalf("provider result: %+v %v", results, err)
					}
				} else {
					if !errors.Is(err, ErrProvider) {
						t.Fatalf("unsafe provider error: %v", err)
					}
					if strings.Contains(err.Error(), key) || strings.Contains(err.Error(), "private provider error") || strings.Contains(err.Error(), "public documentation") {
						t.Fatal("provider failure disclosed credential, query, or body")
					}
				}
				if calls.Load() != 1 {
					t.Fatal("provider retried implicitly")
				}
			})
		}
	}
}

func TestPrivateDestinationsRequireExplicitNetworkPolicy(t *testing.T) {
	f := newFixture(t, Retention{})
	f.s.network = netpolicy.Policy{}
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "text/plain")
		fmt.Fprint(w, "must not fetch")
	}))
	defer server.Close()
	if _, err := f.s.Fetch(context.Background(), FetchRequest{Access: f.a, URL: server.URL}); err == nil {
		t.Fatal("private destination allowed implicitly")
	}
	if calls.Load() != 0 {
		t.Fatal("private request reached server")
	}
}
