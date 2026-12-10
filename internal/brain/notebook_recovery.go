package brain

import (
	"context"
	"errors"

	"github.com/neur0map/prowl/internal/knowledge"
)

// Privacy recovery never publishes a new external root. An uncommitted transfer
// is aborted; an already-published transfer only finishes its existing journal.
func (c *Catalog) privacyNotebook(ctx context.Context, b Binding, n *knowledge.Notebook) (*knowledge.Notebook, error) {
	canAbort := func(ctx context.Context, source, destination string) error {
		current, e := c.binding(ctx, b.Owner)
		if e != nil {
			return e
		}
		if current.MemoryRoot != source {
			return ErrConflict
		}
		return nil
	}
	if e := n.AbortRelocation(ctx, canAbort); e == nil {
		return n, nil
	} else if !errors.Is(e, knowledge.ErrNotebookConflict) && !errors.Is(e, ErrConflict) {
		return n, e
	}
	recovered, e := n.RecoverRelocation(ctx, func(ctx context.Context, source, destination string) error {
		current, e := c.binding(ctx, b.Owner)
		if e != nil {
			return e
		}
		if current.MemoryRoot != destination {
			return ErrPolicy
		}
		return nil
	})
	if e != nil {
		return n, e
	}
	return recovered, nil
}
