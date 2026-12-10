// Package core holds the interfaces between the daemon and its subsystems.
// This excerpt keeps only the contracts the index engine implements and uses.
package core

import (
	"context"
	"ryoku-rashin/internal/protocol"
)

// Broadcaster sends a global event to every subscribed client.
type Broadcaster interface {
	Broadcast(event string, data any)
}

// Indexer is the index engine behind the index.* methods and Ask's search
// tools.
type Indexer interface {
	List(ctx context.Context) ([]protocol.IndexInfo, error)
	Add(ctx context.Context, p protocol.IndexAddParams) (protocol.IndexInfo, error)
	Remove(ctx context.Context, ref protocol.IndexRef) error
	Refresh(ctx context.Context, ref protocol.IndexRef) (protocol.IndexInfo, error)
	Status(ctx context.Context, ref protocol.IndexRef) (protocol.IndexInfo, error)
	Search(ctx context.Context, p protocol.SearchParams) (protocol.SearchResult, error)
	Find(ctx context.Context, p protocol.NameParams) (protocol.SymbolsResult, error)
	Def(ctx context.Context, p protocol.NameParams) (protocol.DefResult, error)
	Outline(ctx context.Context, p protocol.PathParams) (protocol.SymbolsResult, error)
	References(ctx context.Context, p protocol.NameParams) (protocol.ReferencesResult, error)
	Peek(ctx context.Context, p protocol.PeekParams) (protocol.PeekResult, error)
	Overview(ctx context.Context, ref protocol.IndexRef) (protocol.Overview, error)
	Impact(ctx context.Context, p protocol.PathParams) (protocol.Impact, error)
	Wip(ctx context.Context, p protocol.WipParams) (protocol.WipResult, error)
	Changed(ctx context.Context, p protocol.WipParams) (protocol.WipResult, error)
	// Busy reports a running refresh or embedding job.
	Busy() bool
	// Release drops loaded indexes and the embedding model.
	Release()
	Close() error
}
