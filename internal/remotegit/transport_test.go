package remotegit

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/neur0map/prowl/internal/netpolicy"
)

func TestHTTPSRedirectNeverForwardsAuthorization(t *testing.T) {
	testEnvironment(t)
	var destinationRequests atomic.Int32
	destination := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		destinationRequests.Add(1)
		t.Errorf("followed redirect with Authorization=%q", r.Header.Get("Authorization"))
	}))
	defer destination.Close()
	redirect := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture" {
			t.Error("missing exact-origin credential")
		}
		http.Redirect(w, r, destination.URL+"/stolen", http.StatusTemporaryRedirect)
	}))
	defer redirect.Close()
	c, err := New(Config{URL: redirect.URL + "/repo.git", AccessScope: "owner", Authorization: "Bearer fixture", CacheDir: t.TempDir(), Policy: netpolicy.Policy{AllowPrivate: true}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.http.Transport = redirect.Client().Transport
	if _, result, err := c.Open(context.Background(), OpenRequest{}); err == nil || result.Coverage.Complete {
		t.Fatalf("followed redirect %#v %v", result, err)
	}
	if destinationRequests.Load() != 0 {
		t.Fatal("credential-bearing redirect reached another origin")
	}
}
func TestExplicitTransportAndLazyConstruction(t *testing.T) {
	testEnvironment(t)
	fixture := newFixture(t)
	bare := fixture.bare(t)
	cache := filepath.Join(t.TempDir(), "not-created")
	t.Setenv("PATH", t.TempDir())
	local, err := New(Config{URL: bare, Transport: Local, AccessScope: "fixture", CacheDir: cache})
	if err != nil {
		t.Fatal(err)
	}
	defer local.Close()
	if _, err := os.Stat(cache); !os.IsNotExist(err) {
		t.Fatalf("constructor eagerly opened cache: %v", err)
	}
	if _, err := New(Config{URL: "ssh://git@example.invalid/repo.git", AccessScope: "owner", CacheDir: cache}); err == nil {
		t.Fatal("implicit SSH transport")
	}
	selected, err := New(Config{URL: "ssh://git@example.invalid/repo.git", Transport: SSH, AccessScope: "owner", CacheDir: cache})
	if err != nil {
		t.Fatal(err)
	}
	defer selected.Close()
	if _, err := os.Stat(filepath.Join(os.Getenv("HOME"), ".ssh")); !os.IsNotExist(err) {
		t.Fatalf("constructor changed SSH state: %v", err)
	}
	for _, address := range []string{"ssh://git@example.invalid/repo';touch-secret", "ssh://git@example.invalid/a/../repo", "ssh://git:password@example.invalid/repo"} {
		if _, err := New(Config{URL: address, Transport: SSH, AccessScope: "owner", CacheDir: cache}); err == nil {
			t.Fatalf("accepted unsafe SSH URL %q", address)
		}
	}
	if _, err := New(Config{URL: "https://user:do-not-echo@example.invalid:bad/repo", AccessScope: "owner", CacheDir: cache}); err == nil || strings.Contains(err.Error(), "do-not-echo") {
		t.Fatalf("credential leak in URL error: %v", err)
	}
	if _, err := New(Config{URL: "https://example.invalid/repo"}); err == nil {
		t.Fatal("implicit broad cache authorization scope")
	}
}
