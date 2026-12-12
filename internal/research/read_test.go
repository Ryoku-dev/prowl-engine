package research

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/neur0map/prowl/internal/brain"
	"github.com/neur0map/prowl/internal/netpolicy"
)

func TestExplicitStatelessReadNeedsNoWorkspaceOwnerBrainOrCache(t *testing.T) {
	home := t.TempDir()
	brainHome := filepath.Join(home, "must-not-exist", "brain")
	t.Setenv("HOME", home)
	t.Setenv("PROWL_BRAIN_HOME", brainHome)
	t.Setenv("PROWL_LEARNING", "off")
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, "absent-data"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, "absent-state"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "absent-config"))
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.RawQuery != "" {
			t.Error("stateless reader manufactured a query")
		}
		w.Header().Set("Content-Type", "text/plain")
		fmt.Fprint(w, "fresh\r\nexternal evidence\n")
	}))
	defer server.Close()
	options := ReadOptions{Network: netpolicy.Policy{AllowPrivate: true}}
	if _, err := Read(context.Background(), options, ReadRequest{URL: server.URL}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("implicit read allowed: %v", err)
	}
	if calls.Load() != 0 {
		t.Fatal("implicit read reached network")
	}
	result, err := Read(context.Background(), options, ReadRequest{URL: server.URL, Explicit: true})
	if err != nil {
		t.Fatal(err)
	}
	if string(result.Raw) != "fresh\r\nexternal evidence\n" || result.Text != "fresh\nexternal evidence\n" || result.RawHash != hashBytes(result.Raw) || result.TextHash != hashBytes([]byte(result.Text)) || result.Source.Trust != ExternalTrust {
		t.Fatalf("stateless evidence lost exact provenance: %+v", result)
	}
	if _, err = os.Stat(brainHome); !os.IsNotExist(err) {
		t.Fatalf("stateless read created/opened brain state: %v", err)
	}
	if _, err = os.Stat(filepath.Join(home, "research")); !os.IsNotExist(err) {
		t.Fatalf("stateless read created cache state: %v", err)
	}
}

func TestAutomaticOffBlocksCacheButNotExplicitFreshRead(t *testing.T) {
	for _, mode := range []string{"off", "0", "false", "effective-config", "sensitive", "excluded", "memory-off"} {
		t.Run(mode, func(t *testing.T) {
			f := newFixture(t, Retention{})
			cached := f.put(t, "https://example.org/private-cache", "cached private saffron")
			pending := f.request(t, context.Background(), f.a, "https://example.org/captured", "captured before off")
			switch mode {
			case "effective-config":
				path := filepath.Join(f.root, ".prowl")
				if err := os.Mkdir(path, 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(path, "learning.toml"), []byte("enabled = false\n"), 0600); err != nil {
					t.Fatal(err)
				}
			case "sensitive":
				f.registry.change(func(b *brain.Binding) { b.Policy.Sensitive = true; b.PolicyVersion++ })
			case "excluded":
				f.registry.change(func(b *brain.Binding) { b.Policy.Excluded = true; b.PolicyVersion++ })
			case "memory-off":
				f.registry.change(func(b *brain.Binding) { b.Policy.MemoryEnabled = false; b.PolicyVersion++ })
			default:
				t.Setenv("PROWL_LEARNING", mode)
			}
			if _, err := f.s.Begin(context.Background(), f.a); !errors.Is(err, ErrPolicy) {
				t.Fatalf("automatic ingress admitted with %s: %v", mode, err)
			}
			if _, err := f.s.Put(context.Background(), pending); !errors.Is(err, ErrPolicy) {
				t.Fatalf("captured ingress persisted after %s: %v", mode, err)
			}
			if _, err := f.s.Get(context.Background(), GetRequest{Access: f.a, ID: cached.ID}); !errors.Is(err, ErrPolicy) {
				t.Fatalf("old cache accessible with %s: %v", mode, err)
			}
			provider := &hostProvider{}
			if _, err := f.s.ProviderSearch(context.Background(), ProviderSearchRequest{Access: f.a, Provider: provider, Query: ProviderQuery{Explicit: true, Query: "public docs"}}); !errors.Is(err, ErrPolicy) || provider.calls != 0 {
				t.Fatalf("automatic provider bypassed %s: %v", mode, err)
			}
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				calls.Add(1)
				w.Header().Set("Content-Type", "text/plain")
				fmt.Fprint(w, "fresh unrelated external result")
			}))
			defer server.Close()
			if _, err := f.s.Fetch(context.Background(), FetchRequest{Access: f.a, URL: server.URL}); !errors.Is(err, ErrPolicy) || calls.Load() != 0 {
				t.Fatalf("automatic fetch bypassed %s: %v", mode, err)
			}
			fresh, err := f.s.Read(context.Background(), ReadRequest{URL: server.URL, Explicit: true})
			if err != nil {
				t.Fatalf("explicit fresh read confused with cache under %s: %v", mode, err)
			}
			if !strings.Contains(fresh.Text, "fresh unrelated") || strings.Contains(fresh.Text, "saffron") {
				t.Fatal("fresh read returned cached material")
			}
			var count int
			if err = f.s.db.QueryRow(`SELECT count(*) FROM research_records`).Scan(&count); err != nil || count != 1 {
				t.Fatal("no-retain read persisted content")
			}
			if _, err = f.s.Clear(context.Background(), f.a); err != nil {
				t.Fatalf("privacy deletion denied under %s: %v", mode, err)
			}
		})
	}
}

func TestStatelessReadStillEnforcesNetworkAndResponseBudgets(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "text/plain")
		fmt.Fprint(w, strings.Repeat("x", 100))
	}))
	defer server.Close()
	if _, err := Read(context.Background(), ReadOptions{}, ReadRequest{URL: server.URL, Explicit: true}); err == nil || calls.Load() != 0 {
		t.Fatal("stateless read bypassed private-network defaults")
	}
	if _, err := Read(context.Background(), ReadOptions{Network: netpolicy.Policy{AllowPrivate: true}, MaxBytes: 32}, ReadRequest{URL: server.URL, Explicit: true}); err == nil {
		t.Fatal("stateless read silently truncated oversize source")
	}
}
