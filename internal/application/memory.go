package application

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/neur0map/prowl/internal/assist"
	"github.com/neur0map/prowl/internal/brain"
	"github.com/neur0map/prowl/internal/config"
	contextpacket "github.com/neur0map/prowl/internal/context"
	"github.com/neur0map/prowl/internal/learning"
	"github.com/neur0map/prowl/internal/workspace"
)

// importLegacyMemory is reserved for source assembly. Boot and memory-only
// facades must not scan old knowledge or touch an old source database.
func importLegacyMemory(ctx context.Context, state *workspace.Workspace, catalog *brain.Catalog) error {
	if state.LegacyPath == "" {
		return nil
	}
	root := filepath.Join(state.LegacyPath, "knowledge")
	if _, err := os.Lstat(root); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	_, err := catalog.ImportLegacy(ctx, brain.LegacyImportRequest{Owner: brainOwner(state), KnowledgeRoot: root, DatabasePath: state.LegacyDB, Budget: brain.Budget{}})
	if errors.Is(err, brain.ErrPolicy) {
		return nil
	}
	return err
}

func configureContextMemory(ctx context.Context, state *workspace.Workspace, cfg config.Config, service *contextpacket.Service, catalog *brain.Catalog, inferencer assist.Inferencer, enableAI bool, profiles *modelProfiles) error {
	service.Brain = catalog
	service.MemoryOwner = brainOwner(state)
	service.MemorySession = SessionID
	service.Research = cachedResearch{start: state.Root}
	learningConfig, err := learning.LoadConfigContext(ctx, filepath.Join(state.Path, "learning.toml"))
	if err != nil {
		return err
	}
	service.IgnoreAutomatic = !learningConfig.Enabled
	if inferencer != nil && inferencerEmbeds(inferencer) {
		service.Embedder = inferencer
	}
	if spec := knowledgeCompanion(cfg); spec != "" && enableAI && cfg.AI.Enabled {
		model, err := optionalModels.Open(ctx, spec)
		if err == nil {
			service.KnowledgeEmbedder = profiles.wrap(model)
		} else {
			fmt.Fprintf(os.Stderr, "prowl: optional knowledge companion unavailable; keeping bundled retrieval: %v\n", err)
		}
	}
	if !learningConfig.Enabled {
		return nil
	}
	rootIdentity, err := os.Stat(state.Root)
	if err != nil {
		return err
	}
	owner := brainOwner(state)
	service.OnSearch = func(ctx context.Context, request contextpacket.Request, packet contextpacket.Packet) {
		if ctx.Err() != nil || len(request.Question) > 2048 || packet.TraceID == "" {
			return
		}
		current, err := os.Stat(state.Root)
		if err != nil || !os.SameFile(rootIdentity, current) {
			return
		}
		evidence := make([]learning.Evidence, 0, 4)
		for _, item := range packet.Items {
			if item.Kind != "source" {
				continue
			}
			for _, citation := range item.Citations {
				if citation.Path == "" || citation.LineStart < 1 {
					continue
				}
				// Packet digests cover the returned, possibly redacted excerpt.
				// Let learning hash the normalized source region under its root.
				end := citation.LineEnd
				if citation.HashLineEnd != 0 {
					end = citation.HashLineEnd
				}
				evidence = append(evidence, learning.Evidence{Path: citation.Path, LineStart: citation.LineStart, LineEnd: end})
				break
			}
			if len(evidence) == 4 {
				break
			}
		}
		if len(evidence) == 0 {
			return
		}
		ctx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
		defer cancel()
		session := SessionID(ctx)
		_, _ = catalog.Observe(ctx, brain.Observation{
			Key:       brain.EventKey{Owner: owner, ProducerID: "application.context.search", Epoch: "v1", ID: packet.TraceID},
			SessionID: session,
			Origin:    brain.Origin{Owner: owner, Root: state.Root},
			Event: learning.Event{Version: 1, Kind: "query", Session: session, Project: state.Root, Origin: "tool",
				ProducerID: "application.context.search", Epoch: "v1", EventID: packet.TraceID,
				Topic: "query:" + strings.Join(strings.Fields(strings.ToLower(request.Question)), " "),
				Query: request.Question, Outcome: "success", Evidence: evidence},
		})
	}
	return nil
}

func knowledgeCompanion(cfg config.Config) string {
	if spec := os.Getenv("PROWL_KNOWLEDGE_MODEL"); spec != "" {
		return spec
	}
	return cfg.AI.KnowledgeModel
}
