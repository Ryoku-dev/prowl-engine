package embedded_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/neur0map/prowl/pkg/embedded"
)

func isolateNativeSDK(t *testing.T) string {
	t.Helper()
	for _, key := range []string{"HOME", "PROWL_BRAIN_HOME", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME"} {
		t.Setenv(key, t.TempDir())
	}
	t.Setenv("PROWL_SESSION_ID", "unrelated-host-default")
	t.Setenv("PROWL_LEARNING", "off")
	return t.TempDir()
}

func TestExternalSDKStatelessResearchAndCancellation(t *testing.T) {
	workdir := isolateNativeSDK(t)
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte("<!doctype html><html><head><title>SDK fixture</title></head><body><main><p>Public SDK needle.</p></main></body></html>"))
	}))
	defer server.Close()
	ctx := embedded.WithSession(context.Background(), "")
	req := embedded.ResearchRequest{Operation: "fetch", URL: server.URL, NoRetain: true, AllowPrivate: true}
	raw, err := embedded.RunResearch(ctx, workdir, req)
	if err != nil {
		t.Fatal(err)
	}
	var page struct {
		Text     string                  `json:"text"`
		TextHash string                  `json:"text_hash"`
		Retained bool                    `json:"retained"`
		Source   embedded.EvidenceSource `json:"source"`
	}
	if err := json.Unmarshal(raw, &page); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(page.Text, "Public SDK needle") || len(page.TextHash) != 64 || page.Retained || page.Source.URI == "" {
		t.Fatalf("stateless page = %s", raw)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := embedded.RunResearch(cancelled, workdir, req); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled read = %v", err)
	}
	if requests.Load() != 1 {
		t.Fatalf("cancelled request reached network: %d requests", requests.Load())
	}
	for _, path := range []string{workdir, os.Getenv("PROWL_BRAIN_HOME")} {
		entries, err := os.ReadDir(path)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 0 {
			t.Fatalf("stateless request created managed state at %s: %v", path, entries)
		}
	}
}

func TestExternalSDKNativeMetadataAndUnavailableGitStayHonest(t *testing.T) {
	workdir := isolateNativeSDK(t)
	result, err := embedded.Browse(context.Background(), workdir, embedded.BrowserRequest{Operation: "capabilities", Executable: filepath.Join(workdir, "missing-browser")})
	if err != nil {
		t.Fatal(err)
	}
	if result.Capability.Available || result.Capability.Validated || result.Capability.Reason == "" {
		t.Fatalf("unavailable capability = %+v", result.Capability)
	}
	raw, err := embedded.InspectGit(context.Background(), workdir, embedded.GitRequest{Operation: "search", Pattern: "needle"})
	if err != nil {
		t.Fatal(err)
	}
	var git struct {
		Coverage embedded.EvidenceCoverage `json:"coverage"`
	}
	if err := json.Unmarshal(raw, &git); err != nil {
		t.Fatal(err)
	}
	if git.Coverage.Complete || git.Coverage.Reason == "" {
		t.Fatalf("missing repository claimed complete evidence: %s", raw)
	}
	if _, err := os.Stat(filepath.Join(workdir, ".prowl")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("metadata initialized a source project: %v", err)
	}
}

func TestExternalSDKCompositeEvidenceUsesPublicSnakeCaseTypes(t *testing.T) {
	// External hosts can construct every composite input without importing an
	// inaccessible internal package. The serialized anchor is usable by JSON
	// consumers as well as in-process callers.
	req := embedded.ResearchRequest{Operation: "corroborate", ID: "evidence-id", Summary: "Observed success", Evidence: embedded.PositiveEvidence{
		Kind: "user-confirmed", Observation: "Owner confirmed the observed behavior",
		Anchors: []embedded.SourceAnchor{{Path: "sample.go", LineStart: 2, LineEnd: 4, ContentHash: "sha256:" + strings.Repeat("a", 64)}},
	}}
	raw, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	var wire struct {
		Evidence struct {
			Kind    string `json:"kind"`
			Anchors []struct {
				Path  string `json:"path"`
				Start int    `json:"line_start"`
				End   int    `json:"line_end"`
				Hash  string `json:"content_hash"`
			} `json:"anchors"`
		} `json:"evidence"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatal(err)
	}
	if wire.Evidence.Kind != "user-confirmed" || len(wire.Evidence.Anchors) != 1 || wire.Evidence.Anchors[0].Start != 2 || wire.Evidence.Anchors[0].End != 4 || wire.Evidence.Anchors[0].Hash != req.Evidence.Anchors[0].ContentHash {
		t.Fatalf("unusable public evidence JSON: %s", raw)
	}
	// Browser action literals also stay entirely within the public SDK.
	_ = embedded.BrowserRequest{Actions: []embedded.BrowserAction{{Kind: embedded.BrowserWaitVisible, Selector: "main"}}}
}
