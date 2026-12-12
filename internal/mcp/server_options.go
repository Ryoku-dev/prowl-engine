package mcp

import (
	"context"
	"fmt"
	"strings"

	"github.com/neur0map/prowl/internal/brain"
	"github.com/neur0map/prowl/internal/capability"
	contextpacket "github.com/neur0map/prowl/internal/context"
	"github.com/neur0map/prowl/internal/knowledge"
	"github.com/neur0map/prowl/internal/query"
	"github.com/neur0map/prowl/internal/store"
	"github.com/neur0map/prowl/internal/workspace"
)

// Surface selects MCP tool registration without changing legacy schemas.
type Surface string

const (
	SurfaceLegacy   Surface = "legacy"
	SurfaceCore     Surface = "core"
	SurfaceResearch Surface = "research"
	SurfaceAll      Surface = "all"
)

// ParseSurface validates an MCP compatibility surface selector.
func ParseSurface(value string) (Surface, error) {
	surface := Surface(strings.ToLower(strings.TrimSpace(value)))
	switch surface {
	case SurfaceLegacy, SurfaceCore, SurfaceResearch, SurfaceAll:
		return surface, nil
	default:
		return "", fmt.Errorf("unknown MCP surface %q (want legacy, core, research, or all)", value)
	}
}

// SourceServices is the atomically published result of lazy source startup.
type SourceServices struct {
	Query        *query.Querier
	Store        *store.Store
	Context      *contextpacket.Service
	Knowledge    *knowledge.Repository
	Capabilities *capability.Catalog
	Reindex      ReindexFunc
	Doctor       DoctorFunc
	BeforeCall   func(context.Context) error
}

// SourceLoader initializes source services on the first source operation.
// Failed or canceled attempts may be retried; the caller owns service cleanup.
type SourceLoader func(context.Context) (SourceServices, error)

// ServerOptions supplies shared v2 services and workspace paths.
type ServerOptions struct {
	Surface      Surface
	Context      *contextpacket.Service
	Knowledge    *knowledge.Repository
	Capabilities *capability.Catalog
	Root         string
	BeforeCall   func(context.Context) error
	Workspace    *workspace.Workspace
	Brain        *brain.Catalog
	LoadSource   SourceLoader
	// NativeStart is the host's working directory, including unattached folders.
	NativeStart string
	Native      NativeOptions
}

func (options *ServerOptions) normalize() {
	if options.Surface == "" {
		options.Surface = SurfaceLegacy
	}
}
