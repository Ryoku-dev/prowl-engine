package application

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/neur0map/prowl/internal/assist"
	"github.com/neur0map/prowl/internal/companion"
	"github.com/neur0map/prowl/internal/config"
	contextpacket "github.com/neur0map/prowl/internal/context"
	"github.com/neur0map/prowl/internal/learning"
	"github.com/neur0map/prowl/internal/workspace"
)

func configureContextMemory(ctx context.Context, state *workspace.Workspace, cfg config.Config, service *contextpacket.Service, inferencer assist.Inferencer, enableAI bool) {
	if inferencer != nil && inferencerEmbeds(inferencer) {
		service.Embedder = inferencer
	}
	if spec := knowledgeCompanion(cfg); spec != "" && enableAI && cfg.AI.Enabled {
		model, err := companion.Open(ctx, spec)
		if err == nil {
			service.KnowledgeEmbedder = model
		} else {
			fmt.Fprintf(os.Stderr, "prowl: optional knowledge companion unavailable; keeping bundled retrieval: %v\n", err)
		}
	}
	engine, err := learning.ForWorkspace(state)
	if err != nil || !engine.Enabled() {
		service.IgnoreAutomatic = true
		return
	}
	service.OnSearch = func(request contextpacket.Request, packet contextpacket.Packet) {
		if len(request.Question) > 2048 {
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
				evidence = append(evidence, learning.Evidence{Path: citation.Path, LineStart: citation.LineStart, LineEnd: citation.LineEnd})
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
		_, _ = engine.ObserveQuery(ctx, os.Getenv("PROWL_SESSION_ID"), request.Question, evidence)
	}
}

func knowledgeCompanion(cfg config.Config) string {
	if spec := os.Getenv("PROWL_KNOWLEDGE_MODEL"); spec != "" {
		return spec
	}
	return cfg.AI.KnowledgeModel
}
