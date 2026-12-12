package docs

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func publishedPage(t *testing.T, home, source string, cfg CrawlConfig) []byte {
	t.Helper()
	unlock, err := lockHome(context.Background(), home, false)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	root, err := activeRoot(home)
	if err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(filepath.Join(sourcesDir(root), source, urlToRelPath(cfg.Start)))
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func TestFailedRemoteRefreshPreservesManifestContentAndIndex(t *testing.T) {
	var fail atomic.Bool
	cfg, _ := fixtureCrawl(t, func(w http.ResponseWriter, r *http.Request) {
		if missingDiscovery(w, r) {
			return
		}
		if fail.Load() {
			http.Error(w, "upstream failed", http.StatusServiceUnavailable)
			return
		}
		htmlPage(w, "The battery widget reports charge and warns about depleted power.")
	})
	home := t.TempDir()
	if _, err := AddRemote(context.Background(), home, "battery", cfg.Start, cfg); err != nil {
		t.Fatal(err)
	}
	before := publishedPage(t, home, "battery", cfg)
	pointer, err := os.ReadFile(filepath.Join(home, "CURRENT"))
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := LoadManifest(home)
	if err != nil {
		t.Fatal(err)
	}
	fail.Store(true)
	if _, err := AddRemote(context.Background(), home, "battery", cfg.Start, cfg); err == nil {
		t.Fatal("failed refresh published")
	}
	afterPointer, err := os.ReadFile(filepath.Join(home, "CURRENT"))
	if err != nil || !bytes.Equal(pointer, afterPointer) {
		t.Fatalf("generation changed on failure: %q -> %q %v", pointer, afterPointer, err)
	}
	if !bytes.Equal(before, publishedPage(t, home, "battery", cfg)) {
		t.Fatal("previous page content was lost")
	}
	afterManifest, err := LoadManifest(home)
	if err != nil || len(afterManifest.Sources) != 1 || afterManifest.Sources[0] != manifest.Sources[0] {
		t.Fatalf("manifest changed on failed refresh: %+v %v", afterManifest, err)
	}
	packet, err := Search(home, "battery widget charge", 500)
	if err != nil || len(packet.Items) == 0 {
		t.Fatalf("previous index unavailable: %+v %v", packet, err)
	}
}

func TestIncompleteRemoteRefreshPreservesSuccessfulCorpus(t *testing.T) {
	var expand atomic.Bool
	cfg, _ := fixtureCrawl(t, func(w http.ResponseWriter, r *http.Request) {
		if missingDiscovery(w, r) {
			return
		}
		body := "original guide content"
		if expand.Load() {
			body += `<a href="/extra">extra guide</a>`
		}
		htmlPage(w, body)
	})
	home := t.TempDir()
	if _, err := AddRemote(context.Background(), home, "guide", cfg.Start, cfg); err != nil {
		t.Fatal(err)
	}
	before := publishedPage(t, home, "guide", cfg)
	expand.Store(true)
	cfg.MaxPages = 1
	if _, err := AddRemote(context.Background(), home, "guide", cfg.Start, cfg); err == nil {
		t.Fatal("partial page budget was treated as complete")
	}
	if !bytes.Equal(before, publishedPage(t, home, "guide", cfg)) {
		t.Fatal("incomplete refresh replaced successful corpus")
	}
	cfg.AllowPartial = true
	result, err := AddRemote(context.Background(), home, "guide", cfg.Start, cfg)
	if err != nil {
		t.Fatal(err)
	}
	coverage := result.Coverage
	if coverage.Complete || !strings.Contains(coverage.Reason, "page limit 1") || coverage.Pages != 1 || coverage.Pending != 1 || coverage.Requests != 3 || coverage.Frontier != 4 {
		t.Fatalf("partial coverage missing or falsely complete: %+v", coverage)
	}
	if result.Source.Coverage != coverage {
		t.Fatalf("source/result coverage differs: %+v %+v", result.Source.Coverage, coverage)
	}
	m, err := LoadManifest(home)
	if err != nil || len(m.Sources) != 1 || m.Sources[0].Coverage != coverage {
		t.Fatalf("persisted partial coverage missing: %+v %v", m, err)
	}
	partial := publishedPage(t, home, "guide", cfg)
	if bytes.Equal(before, partial) || !strings.Contains(string(partial), "extra guide") {
		t.Fatalf("explicit partial content was not published: %q", partial)
	}
}

func TestRemote304KeepsIndexedDocumentStable(t *testing.T) {
	var notModified atomic.Int32
	cfg, _ := fixtureCrawl(t, func(w http.ResponseWriter, r *http.Request) {
		if missingDiscovery(w, r) {
			return
		}
		if r.Header.Get("If-None-Match") == `"immutable"` {
			notModified.Add(1)
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"immutable"`)
		htmlPage(w, "The immutable battery guide describes charge measurements.")
	})
	home := t.TempDir()
	if _, err := AddRemote(context.Background(), home, "guide", cfg.Start, cfg); err != nil {
		t.Fatal(err)
	}
	before := publishedPage(t, home, "guide", cfg)
	if _, err := AddRemote(context.Background(), home, "guide", cfg.Start, cfg); err != nil {
		t.Fatal(err)
	}
	if notModified.Load() != 1 || !bytes.Equal(before, publishedPage(t, home, "guide", cfg)) {
		t.Fatal("304 content or independent validators changed")
	}
	packet, err := Search(home, "immutable battery guide", 500)
	if err != nil || len(packet.Items) == 0 {
		t.Fatalf("304 indexed retrieval: %+v %v", packet, err)
	}
}

func TestConcurrentRemoteRefreshAndReaders(t *testing.T) {
	var version atomic.Int32
	version.Store(1)
	cfg, _ := fixtureCrawl(t, func(w http.ResponseWriter, r *http.Request) {
		if missingDiscovery(w, r) {
			return
		}
		htmlPage(w, fmt.Sprintf("The battery widget charge guide is complete at version %d.", version.Load()))
	})
	home := t.TempDir()
	if _, err := AddRemote(context.Background(), home, "guide", cfg.Start, cfg); err != nil {
		t.Fatal(err)
	}
	version.Store(2)
	var wg sync.WaitGroup
	results := make(chan error, 8)
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := AddRemote(context.Background(), home, "guide", cfg.Start, cfg)
			results <- err
		}()
	}
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			packet, err := Search(home, "battery widget charge guide", 500)
			if err == nil && len(packet.Items) == 0 {
				err = fmt.Errorf("reader saw an empty/incomplete index")
			}
			results <- err
		}()
	}
	wg.Wait()
	close(results)
	for err := range results {
		if err != nil {
			t.Fatal(err)
		}
	}
	if !strings.Contains(string(publishedPage(t, home, "guide", cfg)), "version 2") {
		t.Fatal("winner was not completely published")
	}
	m, err := LoadManifest(home)
	if err != nil || len(m.Sources) != 1 || m.Sources[0].Pages != 1 {
		t.Fatalf("concurrent manifest: %+v %v", m, err)
	}
}

func TestFailedLocalRefreshAndSlugCollisionPreserveCorpus(t *testing.T) {
	home, source := t.TempDir(), t.TempDir()
	mustWrite(t, filepath.Join(source, "guide.md"), "# Battery\n\nThe battery widget reports charge and power.")
	if _, err := AddLocal(context.Background(), home, "A B", source); err != nil {
		t.Fatal(err)
	}
	if _, err := AddLocal(context.Background(), home, "A-B", source); err == nil {
		t.Fatal("source slug collision overwrote another source")
	}
	mustWrite(t, filepath.Join(source, "guide.mdx"), "# Colliding destination")
	if _, err := AddLocal(context.Background(), home, "A B", source); err == nil {
		t.Fatal("ambiguous local Markdown destinations were published")
	}
	packet, err := Search(home, "battery widget charge power", 500)
	if err != nil || len(packet.Items) == 0 {
		t.Fatalf("failed local refresh lost previous index: %+v %v", packet, err)
	}
}

func TestAllowPartialNeverPublishesTransportSecurityOrCacheFailures(t *testing.T) {
	var failure atomic.Int32
	cfg, _ := fixtureCrawl(t, func(w http.ResponseWriter, r *http.Request) {
		if missingDiscovery(w, r) {
			return
		}
		if r.URL.Path != "/extra" {
			body := "original complete guide"
			if failure.Load() > 0 {
				body = `new guide must remain staged <a href="/extra">extra</a>`
			}
			htmlPage(w, body)
			return
		}
		switch failure.Load() {
		case 1:
			http.Error(w, "upstream failed", http.StatusServiceUnavailable)
		case 2:
			http.Redirect(w, r, "http://127.0.0.1:1/forbidden", http.StatusFound)
		case 3:
			w.WriteHeader(http.StatusNotModified)
		case 4:
			w.Header().Set("Content-Length", "1000")
			fmt.Fprint(w, "truncated")
		case 5:
			w.WriteHeader(http.StatusServiceUnavailable)
			fmt.Fprint(w, strings.Repeat("error body", 1024))
		}
	})
	cfg.AllowPartial = true
	home := t.TempDir()
	initial, err := AddRemote(context.Background(), home, "guide", cfg.Start, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !initial.Coverage.Complete || initial.Coverage.Pending != 0 || initial.Coverage.Reason != "" {
		t.Fatalf("successful source lacks complete coverage: %+v", initial.Coverage)
	}
	before := publishedPage(t, home, "guide", cfg)
	for i, name := range []string{"HTTP", "security", "cache", "transport", "HTTP-error-body-budget"} {
		t.Run(name, func(t *testing.T) {
			failure.Store(int32(i + 1))
			if i == 4 {
				cfg.MaxBytes = 2000
			}
			result, err := AddRemote(context.Background(), home, "guide", cfg.Start, cfg)
			if err == nil {
				t.Fatal("non-budget failure was published as partial")
			}
			if result.Coverage.Complete || result.Coverage.Pages != 1 {
				t.Fatalf("failed refresh coverage: %+v", result.Coverage)
			}
			if !bytes.Equal(before, publishedPage(t, home, "guide", cfg)) {
				t.Fatal("AllowPartial discarded old corpus after fatal refresh failure")
			}
		})
	}
}
