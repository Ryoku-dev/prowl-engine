package application

import (
	"context"
	"errors"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	contextpacket "github.com/neur0map/prowl/internal/context"
	"github.com/neur0map/prowl/internal/embed"
	"github.com/neur0map/prowl/internal/evidence"
	"github.com/neur0map/prowl/internal/index"
	"github.com/neur0map/prowl/internal/modelcache"
	"github.com/neur0map/prowl/internal/query"
	"github.com/neur0map/prowl/internal/remotegit"
	"github.com/neur0map/prowl/internal/store"
)

type RemoteIndex struct {
	Available     int                   `json:"available"`
	Materialized  int                   `json:"materialized"`
	Indexed       int                   `json:"indexed"`
	Symbols       int                   `json:"symbols"`
	Edges         int                   `json:"edges"`
	Coverage      evidence.Coverage     `json:"coverage"`
	CompleteGraph bool                  `json:"complete_graph"`
	Semantic      RemoteSemantic        `json:"semantic"`
	Overview      any                   `json:"overview,omitempty"`
	Context       *contextpacket.Packet `json:"context,omitempty"`
}

// RemoteSemantic reports actual compute admission, not provider token usage.
// Complete covers the materialized indexed scope, not unvisited repository files.
type RemoteSemantic struct {
	Model           string `json:"model,omitempty"`
	EmbeddedChunks  int    `json:"embedded_chunks"`
	RemainingChunks int    `json:"remaining_chunks"`
	EmbeddedInputs  int    `json:"embedded_inputs"`
	InputBytes      int64  `json:"input_bytes"`
	QueryInputs     int    `json:"query_inputs"`
	QueryBytes      int64  `json:"query_bytes"`
	MaxChunks       int    `json:"max_chunks"`
	MaxDurationMS   int    `json:"max_duration_ms"`
	ElapsedMS       int64  `json:"elapsed_ms"`
	Complete        bool   `json:"complete"`
}

type remoteEmbedder struct {
	*embed.Model
	inputs int
	bytes  int64
}

func (model *remoteEmbedder) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	model.inputs += len(texts)
	for _, text := range texts {
		model.bytes += int64(len(text))
	}
	return model.Model.Embed(ctx, texts)
}

func remoteIndex(ctx context.Context, repo *remotegit.Repository, req ExploreRequest, scratch string) (remotegit.Result, any, error) {
	maxChunks := req.Limit
	if maxChunks == 0 {
		maxChunks = 512
	}
	if maxChunks < 1 || maxChunks > 4096 {
		return remotegit.Result{}, nil, errors.New("index chunk limit must be between 1 and 4096")
	}
	materialized, err := repo.Materialize(ctx, remotegit.MaterializeRequest{Paths: remotePaths(req), Full: req.Full, ScratchDir: scratch})
	defer materialized.Cleanup()
	result := materialized.Result
	output := RemoteIndex{Available: materialized.Available, Materialized: materialized.Materialized, Coverage: materialized.IndexCoverage, Semantic: RemoteSemantic{MaxChunks: maxChunks, MaxDurationMS: 5000}}
	if err != nil {
		return result, output, err
	}
	database, err := store.Open(filepath.Join(scratch, "index.db"))
	if err != nil {
		return result, output, err
	}
	defer database.Close()
	// This is deliberately not OpenProject. No remote .prowl settings, plugins,
	// hooks, brain configuration, or model selection enter this source-only index.
	summary, err := index.IndexWithOptionsContext(ctx, database, materialized.Directory, index.Options{})
	output.Indexed, output.Symbols, output.Edges = summary.Indexed, summary.Symbols, summary.Edges
	if err != nil {
		output.Coverage.Complete = false
		output.Coverage.Reason = "index-error"
		result.Coverage = output.Coverage
		return result, output, err
	}
	if output.Indexed != output.Materialized {
		output.Coverage.Complete = false
		output.Coverage.Reason = strings.Trim(output.Coverage.Reason+",index-excluded-or-unsupported", ",")
		output.Coverage.Skipped += output.Materialized - output.Indexed
	}
	bundled, loadErr := embed.Load()
	if loadErr != nil {
		output.Coverage.Complete = false
		output.Coverage.Reason = strings.Trim(output.Coverage.Reason+",semantic-model-unavailable", ",")
		result.Coverage = output.Coverage
		return result, output, loadErr
	}
	// Share only immutable bundled weights. Even --no-retain has no derived data
	// in the process-global model caches, and no disk profile is ever consulted.
	model := &remoteEmbedder{Model: bundled.WithCache(modelcache.Config{Allowed: func(context.Context) bool { return false }})}
	defer model.ClearCaches()
	output.Semantic.Model = model.EmbedModelID()
	started := time.Now()
	vectorCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	pass, vectorErr := index.BuildVectors(vectorCtx, database, model, output.Semantic.Model, index.VectorBudget{MaxChunks: maxChunks, MaxDuration: 5 * time.Second}, nil)
	cancel()
	output.Semantic.ElapsedMS = time.Since(started).Milliseconds()
	output.Semantic.EmbeddedChunks, output.Semantic.RemainingChunks = pass.Embedded, pass.Remaining
	output.Semantic.EmbeddedInputs, output.Semantic.InputBytes = model.inputs, model.bytes
	output.Semantic.Complete = vectorErr == nil && pass.Remaining == 0
	if !output.Semantic.Complete {
		output.Coverage.Complete = false
		reason := "semantic-chunk-limit"
		if vectorErr != nil {
			reason = "semantic-build-error"
		}
		output.Coverage.Reason = strings.Trim(output.Coverage.Reason+","+reason, ",")
	}
	output.CompleteGraph = req.Full && output.Coverage.Complete && output.Semantic.Complete
	result.Coverage = output.Coverage
	if vectorErr != nil {
		return result, output, vectorErr
	}
	if req.Question != "" {
		service := &contextpacket.Service{Store: database, Root: materialized.Directory, Embedder: model}
		packet, searchErr := service.SearchContext(ctx, contextpacket.Request{Question: req.Question, Mode: contextpacket.ModeCompact, BudgetTokens: req.BudgetTokens})
		output.Semantic.QueryInputs = model.inputs - output.Semantic.EmbeddedInputs
		output.Semantic.QueryBytes = model.bytes - output.Semantic.InputBytes
		if searchErr != nil {
			return result, output, searchErr
		}
		// Scratch paths disappear after this call. Rewrite citation recovery to the
		// immutable remote revision, preserving the excerpt's exact content hash.
		for i := range packet.Items {
			packet.Items[i].DetailResource = ""
			for j := range packet.Items[i].Citations {
				citation := &packet.Items[i].Citations[j]
				citation.URI = result.Snapshot.Repository + "#" + result.Snapshot.Commit + ":" + url.PathEscape(citation.Path)
			}
		}
		packet.Next = nil // Scratch context IDs cannot be recovered in a later process.
		output.Context = &packet
	} else {
		output.Overview, err = query.New(database).OverviewContext(ctx, query.DefaultOverviewLimits())
	}
	return result, output, err
}
