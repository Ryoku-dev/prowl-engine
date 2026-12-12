package docs

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/neur0map/prowl/internal/netpolicy"
)

func fixtureCrawl(t *testing.T, handler http.HandlerFunc) (CrawlConfig, *httptest.Server) {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	u, err := url.Parse(server.URL + "/docs")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	return CrawlConfig{Start: u, OutputDir: filepath.Join(root, "pages"), QuarantineDir: filepath.Join(root, "quarantine"), NoLLMS: true, Rate: 1e9, Policy: netpolicy.Policy{AllowPrivate: true}, MaxDuration: 3 * time.Second}, server
}

func missingDiscovery(w http.ResponseWriter, r *http.Request) bool {
	if r.URL.Path == "/robots.txt" || r.URL.Path == "/sitemap.xml" {
		http.NotFound(w, r)
		return true
	}
	return false
}

func htmlPage(w http.ResponseWriter, body string) {
	w.Header().Set("Content-Type", "text/html")
	fmt.Fprint(w, "<html><main><h1>Guide</h1>"+body+"</main></html>")
}

func TestCrawlChunkedOversizePreservesOutput(t *testing.T) {
	cfg, _ := fixtureCrawl(t, func(w http.ResponseWriter, r *http.Request) {
		if missingDiscovery(w, r) {
			return
		}
		w.Header().Set("Content-Type", "text/html")
		w.WriteHeader(200)
		w.(http.Flusher).Flush()
		chunk := bytes.Repeat([]byte("x"), 64<<10)
		for range (maxPageBytes / (64 << 10)) + 1 {
			if _, err := w.Write(chunk); err != nil {
				return
			}
		}
	})
	mustWrite(t, filepath.Join(cfg.OutputDir, "existing.md"), "old corpus")
	if _, err := Crawl(context.Background(), cfg); err == nil {
		t.Fatal("accepted chunked body beyond page limit")
	}
	body, err := os.ReadFile(filepath.Join(cfg.OutputDir, "existing.md"))
	if err != nil || string(body) != "old corpus" {
		t.Fatalf("old corpus lost: %q %v", body, err)
	}
}

func TestCrawlRejectsPrivateUnlessExplicitAndRedirects(t *testing.T) {
	var targetHits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { targetHits.Add(1); htmlPage(w, "private") }))
	defer target.Close()
	cfg, _ := fixtureCrawl(t, func(w http.ResponseWriter, r *http.Request) {
		if missingDiscovery(w, r) {
			return
		}
		http.Redirect(w, r, target.URL+"/private", http.StatusFound)
	})
	if _, err := Crawl(context.Background(), cfg); err == nil {
		t.Fatal("accepted redirect to a different origin")
	}
	if targetHits.Load() != 0 {
		t.Fatal("redirect destination was contacted")
	}
	cfg.Policy.AllowPrivate = false
	if _, err := Crawl(context.Background(), cfg); err == nil {
		t.Fatal("implicitly allowed a loopback source")
	}
}

func TestCrawlSameOriginPrivateRedirectPolicy(t *testing.T) {
	var hits atomic.Int32
	cfg, _ := fixtureCrawl(t, func(w http.ResponseWriter, r *http.Request) {
		if missingDiscovery(w, r) {
			return
		}
		if r.URL.Path == "/docs" {
			http.Redirect(w, r, "/actual", http.StatusFound)
			return
		}
		hits.Add(1)
		htmlPage(w, "same-origin fixture")
	})
	stats, err := Crawl(context.Background(), cfg)
	if err != nil || stats.Pages != 1 || hits.Load() != 1 {
		t.Fatalf("explicitly allowed private fixture: %+v hits=%d err=%v", stats, hits.Load(), err)
	}
}

func TestCrawlCyclicGzipSitemapsAndQueryIdentity(t *testing.T) {
	var mapHits atomic.Int32
	cfg, server := fixtureCrawl(t, func(w http.ResponseWriter, r *http.Request) {
		serverURL := "http://" + r.Host
		switch r.URL.Path {
		case "/robots.txt":
			fmt.Fprint(w, "User-agent: *\nSitemap: "+serverURL+"/index.xml\n")
		case "/index.xml":
			mapHits.Add(1)
			fmt.Fprint(w, `<sitemapindex><sitemap><loc>`+serverURL+`/index.xml</loc></sitemap><sitemap><loc>`+serverURL+`/pages.xml.gz</loc></sitemap></sitemapindex>`)
		case "/pages.xml.gz":
			mapHits.Add(1)
			writer := gzip.NewWriter(w)
			fmt.Fprint(writer, `<urlset><url><loc>`+serverURL+`/guide?lang=go</loc></url><url><loc>`+serverURL+`/guide?lang=rust</loc></url></urlset>`)
			if err := writer.Close(); err != nil {
				return
			}
		default:
			htmlPage(w, "language="+r.URL.RawQuery)
		}
	})
	serverURL := server.URL
	stats, err := Crawl(context.Background(), cfg)
	if err != nil || stats.Pages != 3 || mapHits.Load() != 2 {
		t.Fatalf("cyclic discovery: %+v maps=%d err=%v", stats, mapHits.Load(), err)
	}
	for _, language := range []string{"go", "rust"} {
		u, _ := url.Parse(serverURL + "/guide?lang=" + language)
		body, err := os.ReadFile(filepath.Join(cfg.OutputDir, urlToRelPath(u)))
		if err != nil || !strings.Contains(string(body), "language=lang="+language) {
			t.Fatalf("query variant %s: %q %v", language, body, err)
		}
	}
}

func TestCrawlSitemapAndFrontierBudgets(t *testing.T) {
	for _, mode := range []string{"maps", "locations", "gzip"} {
		t.Run(mode, func(t *testing.T) {
			cfg, _ := fixtureCrawl(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/robots.txt":
					http.NotFound(w, r)
				case "/sitemap.xml":
					switch mode {
					case "maps":
						fmt.Fprint(w, `<sitemapindex><sitemap><loc>/one.xml</loc></sitemap><sitemap><loc>/two.xml</loc></sitemap></sitemapindex>`)
					case "locations":
						fmt.Fprint(w, `<urlset><url><loc>/one</loc></url><url><loc>/two</loc></url></urlset>`)
					case "gzip":
						writer := gzip.NewWriter(w)
						fmt.Fprint(writer, strings.Repeat("x", maxPageBytes+1))
						_ = writer.Close()
					}
				default:
					htmlPage(w, "body")
				}
			})
			if mode == "maps" {
				cfg.MaxSitemaps = 1
			}
			if mode == "locations" {
				cfg.MaxFrontier = 1
			}
			if _, err := Crawl(context.Background(), cfg); err == nil {
				t.Fatal("published incomplete discovery")
			}
			if _, err := os.Stat(cfg.OutputDir); !os.IsNotExist(err) {
				t.Fatalf("incomplete crawl published output: %v", err)
			}
		})
	}
}

func TestCrawlTotalBytesCoverDiscovery(t *testing.T) {
	cfg, _ := fixtureCrawl(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			fmt.Fprint(w, strings.Repeat("# robots padding\n", 128))
			return
		}
		if r.URL.Path == "/llms-full.txt" {
			fmt.Fprint(w, strings.Repeat("# curated padding\n", 128))
			return
		}
		if missingDiscovery(w, r) {
			return
		}
		htmlPage(w, "small page")
	})
	cfg.NoLLMS = false
	cfg.MaxBytes = 2500
	if _, err := Crawl(context.Background(), cfg); err == nil {
		t.Fatal("discovery bypassed shared total bytes")
	}
}

func TestCrawlBoundedAttemptsWithoutUsablePages(t *testing.T) {
	var hits atomic.Int32
	cfg, _ := fixtureCrawl(t, func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if missingDiscovery(w, r) {
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		fmt.Fprint(w, "not a page")
	})
	cfg.MaxRequests = 2
	stats, err := Crawl(context.Background(), cfg)
	if !errors.Is(err, ErrIncomplete) || stats.Requests != 2 || hits.Load() != 2 {
		t.Fatalf("attempt budget: %+v hits=%d err=%v", stats, hits.Load(), err)
	}
}

func TestRobotsSpecificGroupsAndAllow(t *testing.T) {
	rules := parseRobots("User-agent: *\nDisallow: /\nUser-agent: prowl-docs\nDisallow: /private*\nAllow: /private/public$\nCrawl-delay: 0.25\n", defaultUserAgent)
	if rules.disallowed("/guide") || !rules.disallowed("/private/data") || rules.disallowed("/private/public") || !rules.disallowed("/private/public/child") {
		t.Fatal("wrong robots group or longest Allow precedence")
	}
	if rules.delay != 250*time.Millisecond {
		t.Fatalf("crawl-delay=%v", rules.delay)
	}
}

func TestCrawlRobotsAndCancelableRateWait(t *testing.T) {
	var blocked atomic.Int32
	started := make(chan struct{}, 1)
	cfg, _ := fixtureCrawl(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/robots.txt":
			fmt.Fprint(w, "User-agent: *\nDisallow: /private\nCrawl-delay: 10\n")
			started <- struct{}{}
		case "/private":
			blocked.Add(1)
			htmlPage(w, "must not fetch")
		default:
			http.NotFound(w, r)
		}
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { _, err := Crawl(ctx, cfg); done <- err }()
	<-started
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancel returned %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("rate wait did not cancel")
	}
	if blocked.Load() != 0 {
		t.Fatal("robots-blocked page was fetched")
	}
}

func TestCrawlRobotsBlockDiscoveredPages(t *testing.T) {
	var blocked atomic.Int32
	cfg, _ := fixtureCrawl(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/robots.txt":
			fmt.Fprint(w, "User-agent: *\nDisallow: /private\n")
		case "/sitemap.xml":
			http.NotFound(w, r)
		case "/private":
			blocked.Add(1)
			htmlPage(w, "secret")
		default:
			htmlPage(w, `<a href="/private">blocked</a>`)
		}
	})
	stats, err := Crawl(context.Background(), cfg)
	if err != nil || stats.Pages != 1 || blocked.Load() != 0 {
		t.Fatalf("robots exclusion: %+v blocked=%d err=%v", stats, blocked.Load(), err)
	}
}

func TestCrawl304RetainsValidatorsAndStableDocument(t *testing.T) {
	var conditional atomic.Int32
	cfg, _ := fixtureCrawl(t, func(w http.ResponseWriter, r *http.Request) {
		if missingDiscovery(w, r) {
			return
		}
		if r.Header.Get("If-None-Match") == `"v1"` && r.Header.Get("If-Modified-Since") == "Wed, 21 Oct 2015 07:28:00 GMT" {
			conditional.Add(1)
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"v1"`)
		w.Header().Set("Last-Modified", "Wed, 21 Oct 2015 07:28:00 GMT")
		htmlPage(w, "stable page")
	})
	if _, err := Crawl(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(cfg.OutputDir, urlToRelPath(cfg.Start))
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := Crawl(context.Background(), cfg); err != nil {
			t.Fatal(err)
		}
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) || conditional.Load() != 2 {
		t.Fatalf("304 refresh changed document/validators: count=%d equal=%v err=%v", conditional.Load(), bytes.Equal(before, after), err)
	}
}

func TestExtractHTMLCodeFencesAndAbsoluteURLs(t *testing.T) {
	base, _ := url.Parse("https://docs.example/guide/start?old=1")
	code := "\n  first\n\n    ``` literal fence\n  last\n"
	raw := `<html><body><nav>navigation</nav><main><h1>Code</h1><pre><code class="language-go">` + code + `</code></pre><a href="../next?lang=go#part">next</a><img src="./diagram.png"></main></body></html>`
	doc, err := ExtractHTML([]byte(raw), base)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(doc.Markdown, "````go\n"+code+"````") {
		t.Fatalf("preformatted code changed: %q", doc.Markdown)
	}
	if !strings.Contains(doc.Markdown, "https://docs.example/next?lang=go") || !strings.Contains(doc.Markdown, "https://docs.example/guide/diagram.png") {
		t.Fatalf("relative URL survived: %q", doc.Markdown)
	}
	if doc.ContentHash == "" || len(doc.Flags) == 0 || doc.Flags[0] != "external-untrusted" {
		t.Fatalf("missing evidence identity/trust: %+v", doc)
	}
	selected, err := extractHTML([]byte(`<main><p>wrong body</p><section class="theme"><div id="actual"><p>selected body</p></div></section></main>`), base, []string{"section.theme #actual"})
	if err != nil || strings.Contains(selected.Markdown, "wrong body") || !strings.Contains(selected.Markdown, "selected body") {
		t.Fatalf("theme selection: %+v %v", selected, err)
	}
	if _, err := extractHTML([]byte(raw), base, []string{"[data-content]"}); err == nil {
		t.Fatal("unsupported selector silently accepted")
	}
}

func TestConcurrentCrawlRefreshPreservesCompleteWinner(t *testing.T) {
	var version atomic.Int32
	version.Store(1)
	cfg, _ := fixtureCrawl(t, func(w http.ResponseWriter, r *http.Request) {
		if missingDiscovery(w, r) {
			return
		}
		htmlPage(w, fmt.Sprintf("complete version %d", version.Load()))
	})
	if _, err := Crawl(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	version.Store(2)
	var wg sync.WaitGroup
	errors := make(chan error, 2)
	for range 2 {
		wg.Add(1)
		go func() { defer wg.Done(); _, err := Crawl(context.Background(), cfg); errors <- err }()
	}
	wg.Wait()
	close(errors)
	for err := range errors {
		if err != nil {
			t.Fatal(err)
		}
	}
	body, err := os.ReadFile(filepath.Join(cfg.OutputDir, urlToRelPath(cfg.Start)))
	if err != nil || !strings.Contains(string(body), "complete version 2") {
		t.Fatalf("concurrent refresh output: %q %v", body, err)
	}
}

func TestCrawlRedirectAttemptsShareRequestBudget(t *testing.T) {
	var hits atomic.Int32
	cfg, _ := fixtureCrawl(t, func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if missingDiscovery(w, r) {
			return
		}
		http.Redirect(w, r, "/loop?next="+r.URL.Query().Get("next")+"x", http.StatusFound)
	})
	cfg.MaxRequests = 3
	cfg.Policy.MaxRedirects = 100
	stats, err := Crawl(context.Background(), cfg)
	if !errors.Is(err, ErrIncomplete) || stats.Requests != 3 || hits.Load() != 3 {
		t.Fatalf("redirect budget: %+v hits=%d err=%v", stats, hits.Load(), err)
	}
}

func TestCrawlDeadlineCancelsInFlightRequest(t *testing.T) {
	cfg, _ := fixtureCrawl(t, func(w http.ResponseWriter, r *http.Request) {
		if missingDiscovery(w, r) {
			return
		}
		<-r.Context().Done()
	})
	cfg.MaxDuration = 100 * time.Millisecond
	_, err := Crawl(context.Background(), cfg)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("in-flight deadline returned %v", err)
	}
	if _, err := os.Stat(cfg.OutputDir); !os.IsNotExist(err) {
		t.Fatalf("deadline published output: %v", err)
	}
}

func TestCrawlLLMSFastPathUsesSharedBudget(t *testing.T) {
	var pageHits atomic.Int32
	cfg, _ := fixtureCrawl(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/robots.txt":
			http.NotFound(w, r)
		case "/llms-full.txt":
			w.Header().Set("Content-Type", "text/plain")
			fmt.Fprint(w, strings.Repeat("curated documentation\n", 200))
		default:
			pageHits.Add(1)
			htmlPage(w, "should not fetch")
		}
	})
	cfg.NoLLMS = false
	cfg.MaxRequests = 2
	stats, err := Crawl(context.Background(), cfg)
	if err != nil || stats.Pages != 1 || stats.Requests != 2 || pageHits.Load() != 0 {
		t.Fatalf("curated budget: %+v pages=%d err=%v", stats, pageHits.Load(), err)
	}
}

func TestExtractHTMLLongFenceAndSelectedPre(t *testing.T) {
	base, _ := url.Parse("https://docs.example/guide")
	code := strings.Repeat("`", 4096)
	doc, err := extractHTML([]byte("<main><p>not selected</p><pre>"+code+"</pre></main>"), base, []string{"pre"})
	if err != nil {
		t.Fatal(err)
	}
	fence := strings.Repeat("`", 4097)
	if doc.Markdown != fence+"\n"+code+"\n"+fence {
		t.Fatalf("selected pre lost code fidelity or safe fence: %q", doc.Markdown)
	}
}

func TestCrawlFrontierIncludesDiscoveryResources(t *testing.T) {
	var hits atomic.Int32
	cfg, _ := fixtureCrawl(t, func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if missingDiscovery(w, r) {
			return
		}
		htmlPage(w, "page")
	})
	cfg.MaxFrontier = 2
	stats, err := Crawl(context.Background(), cfg)
	if !errors.Is(err, ErrIncomplete) || stats.Requests != 1 || hits.Load() != 1 {
		t.Fatalf("discovery did not share frontier: %+v hits=%d err=%v", stats, hits.Load(), err)
	}
}
