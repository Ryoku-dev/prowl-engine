package application

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/neur0map/prowl/internal/assist"
	"github.com/neur0map/prowl/internal/config"
)

func TestDefaultRetrievalDoesNotProbeOrBorrowExternalHelpers(t *testing.T) {
	var calls atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"models":[{"name":"test-helper"}]}`))
	}))
	defer server.Close()
	cfg := config.Default()
	cfg.AI.AssistModel = "test-helper"
	cfg.AI.OllamaURL = server.URL
	cfg.AI.AgentCommand = "go"
	cfg.AI.Provider = ""
	backend := DefaultInferencer(context.Background(), cfg)
	composite, ok := backend.(assist.Composite)
	if !ok || composite.Emb == nil || composite.Assist != nil || calls.Load() != 0 {
		t.Fatalf("default retrieval invoked an external helper: backend=%T calls=%d", backend, calls.Load())
	}
}
