package embedded

import (
	"context"
	"time"

	"github.com/neur0map/prowl/internal/application"
	"github.com/neur0map/prowl/internal/index"
)

// IndexProgress describes one source refresh and its semantic coverage.
type IndexProgress struct {
	Indexed        int    `json:"indexed"`
	Parsed         int    `json:"parsed"`
	Skipped        int    `json:"skipped"`
	Deleted        int    `json:"deleted"`
	Embedded       int    `json:"embedded"`
	Remaining      int    `json:"remaining"`
	Embedder       bool   `json:"embedder"`
	EmbeddingError string `json:"embedding_error,omitempty"`
}

// Whole reports whether every indexed chunk has an embedding.
func (p IndexProgress) Whole() bool { return p.Remaining == 0 }

// RefreshIndex refreshes an initialized project without changing process cwd.
func RefreshIndex(ctx context.Context, root string) (IndexProgress, error) {
	project, err := application.OpenProject(ctx, root, application.Options{
		EnableAI: true, InferencerProvider: application.DefaultInferencer,
	})
	if err != nil {
		return IndexProgress{}, err
	}
	defer project.Close()
	refresh := project.InitialRefresh
	progress := IndexProgress{
		Indexed: refresh.Summary.Indexed, Parsed: refresh.Summary.Parsed,
		Skipped: refresh.Summary.Skipped, Deleted: refresh.Summary.Deleted,
		Embedded: refresh.Embedded, Remaining: refresh.VectorsRemaining,
		Embedder: project.Inferencer != nil,
	}
	if refresh.EmbeddingError != nil {
		progress.EmbeddingError = refresh.EmbeddingError.Error()
	}
	return progress, nil
}

// WatchProject blocks until cancellation; callbacks run synchronously after a
// debounced burst, so none can outlive this call.
func WatchProject(ctx context.Context, root string, debounce time.Duration, onChange func()) error {
	return index.Watch(ctx, root, debounce, onChange)
}
