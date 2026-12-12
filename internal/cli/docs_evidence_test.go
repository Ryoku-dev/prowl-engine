package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/neur0map/prowl/internal/docs"
)

func TestDocsAddCLICrawlControlsPreserveCoverageAndPreviousCorpus(t *testing.T) {
	isolateCLIBrain(t)
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	home := filepath.Join(t.TempDir(), "docs")
	t.Setenv("PROWL_DOCS_HOME", home)
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		switch r.URL.Path {
		case "/complete/":
			fmt.Fprint(w, `<html><body><main><h1>Wrong selection</h1><p>IgnoredMarker</p></main><section id="selected"><h1>CompleteMarker</h1><p>CompleteMarker documents battery widget charge.</p></section></body></html>`)
		case "/partial/":
			fmt.Fprint(w, `<html><body><main><h1>Wrong selection</h1></main><section id="selected"><h1>PartialMarker</h1><p>PartialMarker documents battery widget charge.</p><a href="/partial/next">Next page</a></section></body></html>`)
		case "/partial/next":
			fmt.Fprint(w, `<html><body><section id="selected"><h1>Next page</h1><p>More documentation.</p></section></body></html>`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	root := t.TempDir()
	run := func(path string, flags ...string) ([]byte, error) {
		t.Helper()
		args := []string{"docs", "add", server.URL + path, "--name", "fixture", "--no-llms", "--rate", "10000", "--json"}
		return controlExecute(t, root, append(args, flags...)...)
	}
	if raw, err := run("/complete/"); err == nil || requests.Load() != 0 {
		t.Fatalf("default crawl contacted private destination: %s, %v, requests=%d", raw, err, requests.Load())
	}
	flags := []string{"--allow-private", "--max-requests", "20", "--max-frontier", "32", "--max-bytes", "1048576", "--max-duration", "5s", "--max-sitemaps", "2", "--selector", "#absent", "--selector", "#selected"}
	raw, err := run("/complete/", flags...)
	var added struct {
		Source   docs.Source     `json:"source"`
		Coverage docs.CrawlStats `json:"coverage"`
	}
	if err != nil || json.Unmarshal(raw, &added) != nil || !added.Coverage.Complete || added.Source.Pages != 1 {
		t.Fatalf("complete selected crawl: %s, %v", raw, err)
	}
	assertSearch := func(query string) {
		t.Helper()
		packet, err := docs.Search(home, query, 500)
		if err != nil {
			t.Fatal(err)
		}
		body, err := json.Marshal(packet)
		if err != nil || len(packet.Items) == 0 || !strings.Contains(string(body), query) {
			t.Fatalf("selected source not recoverable for %q: %s, %v", query, body, err)
		}
	}
	assertSearch("CompleteMarker")
	if raw, err := run("/partial/", append(flags, "--max-pages", "1")...); err == nil {
		t.Fatalf("strict page exhaustion succeeded: %s", raw)
	}
	assertSearch("CompleteMarker")
	raw, err = run("/partial/", append(flags, "--max-pages", "1", "--allow-partial")...)
	if err != nil || json.Unmarshal(raw, &added) != nil || added.Coverage.Complete || added.Coverage.Reason == "" || added.Source.Coverage.Complete || added.Source.Pages != 1 || added.Coverage.Pending == 0 {
		t.Fatalf("partial coverage not exposed: %s, %v", raw, err)
	}
	assertSearch("PartialMarker")
	if raw, err := run("/complete/", "--allow-private", "--max-requests", "1"); err == nil {
		t.Fatalf("discovery request cap ignored: %s", raw)
	}
	assertSearch("PartialMarker")
}

func TestDocsAddCLILocalPathHonorsHostRoot(t *testing.T) {
	isolateCLIBrain(t)
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("PROWL_DOCS_HOME", filepath.Join(t.TempDir(), "docs"))
	root := t.TempDir()
	controlWrite(t, root, "manual/guide.md", "# Widget manual\n\nThe battery widget reports charge.\n")
	raw, err := controlExecute(t, root, "docs", "add", "manual", "--local", "--json")
	var result struct {
		Source   docs.Source     `json:"source"`
		Coverage docs.CrawlStats `json:"coverage"`
	}
	if err != nil || json.Unmarshal(raw, &result) != nil || !result.Coverage.Complete || result.Source.Pages != 1 || result.Source.Name != "manual" {
		t.Fatalf("host-relative local ingest: %s, %v", raw, err)
	}
}
