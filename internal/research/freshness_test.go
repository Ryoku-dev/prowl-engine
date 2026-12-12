package research

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func Test304CannotReuseEvidenceFromDifferentFinalDestination(t *testing.T) {
	f := newFixture(t, Retention{})
	var changed atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/entry" {
			if changed.Load() {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			http.Redirect(w, r, "/final", http.StatusFound)
			return
		}
		w.Header().Set("Content-Type", "text/plain")
		w.Header().Set("ETag", `"retained"`)
		fmt.Fprint(w, "exact retained redirect destination")
	}))
	defer server.Close()
	first, err := f.s.Fetch(context.Background(), FetchRequest{Access: f.a, URL: server.URL + "/entry"})
	if err != nil {
		t.Fatal(err)
	}
	changed.Store(true)
	if _, err = f.s.Fetch(context.Background(), FetchRequest{Access: f.a, URL: server.URL + "/entry"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("different destination claimed original bytes: %v", err)
	}
	got, err := f.s.Get(context.Background(), GetRequest{Access: f.a, ID: first.Record.ID})
	if err != nil || got.RawHash != first.Record.RawHash {
		t.Fatalf("rejected 304 changed retained evidence: %+v %v", got, err)
	}
}

func TestForgottenRequestedURLCannotEvadeBarrierByRedirecting(t *testing.T) {
	f := newFixture(t, Retention{})
	var changed atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/entry" {
			target := "/first"
			if changed.Load() {
				target = "/second"
			}
			http.Redirect(w, r, target, http.StatusFound)
			return
		}
		w.Header().Set("Content-Type", "text/plain")
		fmt.Fprint(w, "distinct body at "+r.URL.Path)
	}))
	defer server.Close()
	first, err := f.s.Fetch(context.Background(), FetchRequest{Access: f.a, URL: server.URL + "/entry"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.s.Forget(context.Background(), ForgetRequest{Access: f.a, IDs: []string{first.Record.ID}}); err != nil {
		t.Fatal(err)
	}
	changed.Store(true)
	if _, err = f.s.Fetch(context.Background(), FetchRequest{Access: f.a, URL: server.URL + "/entry"}); !errors.Is(err, ErrBlocked) {
		t.Fatalf("changed redirect bypassed requested-source barrier: %v", err)
	}
}

func TestLatestCheckSelectsCorrectConditionalValidatorWithoutIdentityChurn(t *testing.T) {
	f := newFixture(t, Retention{})
	var body atomic.Int32
	var conditional atomic.Value
	conditional.Store("")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conditional.Store(r.Header.Get("If-None-Match"))
		w.Header().Set("Content-Type", "text/plain")
		if body.Load() == 0 {
			w.Header().Set("ETag", `"A"`)
			fmt.Fprint(w, "version A evidence")
		} else {
			w.Header().Set("ETag", `"B"`)
			fmt.Fprint(w, "version B evidence")
		}
	}))
	defer server.Close()
	a, err := f.s.Fetch(context.Background(), FetchRequest{Access: f.a, URL: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	f.clock.advance(time.Second)
	body.Store(1)
	if _, err = f.s.Fetch(context.Background(), FetchRequest{Access: f.a, URL: server.URL}); err != nil {
		t.Fatal(err)
	}
	f.clock.advance(time.Second)
	body.Store(0)
	again, err := f.s.Fetch(context.Background(), FetchRequest{Access: f.a, URL: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	if again.Record.ID != a.Record.ID || !again.Record.FetchedAt.Equal(a.Record.FetchedAt) {
		t.Fatal("stable content identity acquired a mutable fetch time")
	}
	f.clock.advance(time.Second)
	if _, err = f.s.Fetch(context.Background(), FetchRequest{Access: f.a, URL: server.URL}); err != nil {
		t.Fatal(err)
	}
	if conditional.Load().(string) != `"A"` {
		t.Fatalf("conditional fetch used an older check's validator: %v", conditional.Load())
	}
}

func TestMetadataUpdatesCannotGrowPastRetentionBounds(t *testing.T) {
	f := newFixture(t, Retention{MaxBytes: 4096, MaxRecordBytes: 2048})
	r := f.put(t, "https://example.org/metadata", "bounded metadata content")
	req := f.request(t, context.Background(), f.a, r.Source.URI, "bounded metadata content")
	req.ETag = strings.Repeat("a", 1800)
	if _, err := f.s.Put(context.Background(), req); !errors.Is(err, ErrCapacity) {
		t.Fatalf("metadata growth bypassed record budget: %v", err)
	}
	got, err := f.s.Get(context.Background(), GetRequest{Access: f.a, ID: r.ID})
	if err != nil || got.ETag != "" {
		t.Fatalf("failed update changed metadata: %+v %v", got, err)
	}
}

func TestEncodedCredentialQueryIsRejected(t *testing.T) {
	for _, query := range []string{"public %74oken%3Dprivate-value", `public {"password":"private-value"}`} {
		if err := ValidateProviderQuery(ProviderQuery{Explicit: true, Query: query}); !errors.Is(err, ErrSecret) {
			t.Fatalf("encoded credential accepted: %v", err)
		}
	}
}
