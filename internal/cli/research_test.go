package cli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/neur0map/prowl/internal/application"
	"github.com/neur0map/prowl/internal/research"
)

func TestResearchHostTicketAndSession(t *testing.T) {
	isolateCLIBrain(t)
	root := tinyBrainProject(t)
	ctx, cancel := context.WithTimeout(application.WithRoot(context.Background(), root), 10*time.Second)
	defer cancel()
	in, send := io.Pipe()
	defer send.Close()
	defer in.Close()
	receive, out := io.Pipe()
	defer receive.Close()
	defer out.Close()
	done := make(chan error, 1)
	go func() { done <- captureResearch(ctx, in, json.NewEncoder(out)); out.Close() }()
	start := `{"v":1,"session":"one","producer":"omp","provider":"web_search","kind":"search"}`
	finish := `{"v":1,"results":[{"url":"https://example.com/","title":"Guide","snippet":"plumstone"}],"provenance":{"library":"omp-web-search:fixture"}}`
	if _, err := fmt.Fprintln(send, start); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(receive).ReadString('\n')
	if err != nil || !strings.Contains(line, `"ready":true`) {
		t.Fatalf("capture not ready %q %v", line, err)
	}
	mustBrainCLI(t, root, "", "research", "clear", "--session", "one")
	if _, err = fmt.Fprintln(send, finish); err != nil {
		t.Fatal(err)
	}
	if err = <-done; err == nil {
		t.Fatal("stale ticket revived evidence")
	}
	if got := mustBrainCLI(t, root, "", "research", "list", "--session", "one"); bytes.Contains(got, []byte("Guide")) {
		t.Fatal("discarded result was retained")
	}
	fresh := strings.ReplaceAll(start, "one", "two") + "\n" + finish + "\n"
	ack, err := executeBrainCLI(t, root, fresh, "research", "capture")
	if err != nil || !bytes.Contains(ack, []byte(`"retained":1`)) {
		t.Fatalf("fresh capture: %s %v", ack, err)
	}
	got := mustBrainCLI(t, root, "", "research", "recall", "plumstone", "--session", "two")
	var hits research.SearchResult
	if json.Unmarshal(got, &hits) != nil || len(hits.Hits) != 1 || hits.Hits[0].Record.Trust != research.ExternalTrust {
		t.Fatalf("recall %s", got)
	}
	r := hits.Hits[0].Record
	if r.Provenance.Library != "omp-web-search:fixture" {
		t.Fatalf("missing provider provenance: %+v", r.Provenance)
	}
	if _, err = executeBrainCLI(t, root, "", "research", "show", r.Ref, "--session", "one"); err == nil {
		t.Fatal("foreign ref read")
	}
	if _, err = executeBrainCLI(t, root, "", "research", "clear", "--session", "two", "--response-bytes", "-1"); err == nil {
		t.Fatal("negative budget accepted")
	}
	if got := mustBrainCLI(t, root, "", "research", "show", r.Ref, "--session", "two", "--hash", r.TextHash); !bytes.Contains(got, []byte("plumstone")) {
		t.Fatalf("failed recovery: %s", got)
	}
	contextHit := mustBrainCLI(t, root, "", "context", "get", r.Ref, "--session", "two")
	if !bytes.Contains(contextHit, []byte("plumstone")) {
		t.Fatalf("context lost session evidence: %s", contextHit)
	}
	other, _ := executeBrainCLI(t, root, "", "context", "get", r.Ref, "--session", "one")
	if bytes.Contains(other, []byte("plumstone")) {
		t.Fatalf("context disclosed another session's evidence: %s", other)
	}
	mustBrainCLI(t, root, "", "research", "forget", r.Ref, "--session", "two")
	if _, err = executeBrainCLI(t, root, "", "research", "show", r.ID, "--session", "two"); err == nil {
		t.Fatal("forgotten evidence returned")
	}
}

func TestWebExplicitProviderAndStatelessFetch(t *testing.T) {
	isolateCLIBrain(t)
	root := tinyBrainProject(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/search" {
			if r.URL.Query().Get("q") != "aurora" {
				t.Error("unexpected public query")
			}
			fmt.Fprint(w, `{"results":[{"url":"https://example.org/","title":"Sky","content":"violet aurora"}]}`)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, "<html><body><main><p>honeycomb</p></main></body></html>")
	}))
	defer server.Close()
	page := mustBrainCLI(t, root, "", "web", "fetch", server.URL, "--no-retain", "--allow-private")
	if !bytes.Contains(page, []byte("honeycomb")) {
		t.Fatal(string(page))
	}
	short := mustBrainCLI(t, root, "", "web", "fetch", server.URL, "--no-retain", "--allow-private", "--limit", "4")
	var part struct {
		Text     string
		Coverage struct {
			Complete bool
			Reason   string
		}
	}
	if json.Unmarshal(short, &part) != nil || len(part.Text) > 4 || part.Coverage.Complete || part.Coverage.Reason == "" {
		t.Fatalf("preview coverage: %s", short)
	}
	if _, err := os.Stat(os.Getenv("PROWL_BRAIN_HOME")); !os.IsNotExist(err) {
		t.Fatalf("stateless call opened a brain: %v", err)
	}
	if _, err := executeBrainCLI(t, root, "", "web", "search", "aurora"); err == nil {
		t.Fatal("implicit provider")
	}
	if _, err := executeBrainCLI(t, root, "", "web", "fetch", server.URL, "--no-retain"); err == nil {
		t.Fatal("private network allowed by default")
	}
	if _, err := executeBrainCLI(t, root, "", "web", "fetch", server.URL, "--allow-private", "--no-retain", "--response-bytes", "12"); err == nil {
		t.Fatal("unbounded encoded reply")
	}
	page = mustBrainCLI(t, root, "", "web", "fetch", server.URL, "--allow-private")
	if !bytes.Contains(page, []byte("honeycomb")) || !bytes.Contains(page, []byte("research:v1/")) {
		t.Fatal(string(page))
	}
	result := mustBrainCLI(t, root, "", "web", "search", "aurora", "--provider", "searxng", "--endpoint", server.URL+"/search", "--allow-private")
	if !bytes.Contains(result, []byte("violet aurora")) || !bytes.Contains(result, []byte("research:v1/")) {
		t.Fatal(string(result))
	}
	if _, err := os.Stat(filepath.Join(root, ".prowl")); !os.IsNotExist(err) {
		t.Fatal("web changed project-local config")
	}
}
