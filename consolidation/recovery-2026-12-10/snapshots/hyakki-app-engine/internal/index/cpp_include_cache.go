package index

import (
	"container/list"
	"context"
	"crypto/sha256"
	"strings"
	"sync"

	"github.com/neur0map/prowl/internal/parse/extract"
)

type cppInclude struct {
	line                int
	conditionSource     []byte
	path                string
	system              bool
	compilerMacro       bool
	compilerMacroDirect bool
}

type cppIncludeCacheEntry struct {
	key      [sha256.Size]byte
	includes []cppInclude
	cost     int
}

type cppIncludeCache struct {
	mu                  sync.Mutex
	maxBytes, usedBytes int
	entries             map[[sha256.Size]byte]*list.Element
	lru                 list.List
}

func newCppIncludeCache(maxBytes int) *cppIncludeCache {
	return &cppIncludeCache{maxBytes: maxBytes, entries: make(map[[sha256.Size]byte]*list.Element)}
}

// Parsing is reusable only for identical source bytes; include path probes must
// still be performed on every snapshot because ignored headers can change.
func (c *cppIncludeCache) get(ctx context.Context, source []byte, parse func([]byte) ([]cppInclude, error)) ([]cppInclude, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	key := sha256.Sum256(source)
	c.mu.Lock()
	if item := c.entries[key]; item != nil {
		c.lru.MoveToFront(item)
		includes := item.Value.(cppIncludeCacheEntry).includes
		c.mu.Unlock()
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return includes, nil
	}
	c.mu.Unlock()
	includes, err := parse(source)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	cost := 96 + len(includes)*32
	for _, include := range includes {
		cost += len(include.path)
	}
	if cost > c.maxBytes {
		return includes, nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if item := c.entries[key]; item != nil {
		c.lru.MoveToFront(item)
		return item.Value.(cppIncludeCacheEntry).includes, nil
	}
	for c.usedBytes+cost > c.maxBytes {
		last := c.lru.Back()
		entry := last.Value.(cppIncludeCacheEntry)
		delete(c.entries, entry.key)
		c.usedBytes -= entry.cost
		c.lru.Remove(last)
	}
	c.entries[key] = c.lru.PushFront(cppIncludeCacheEntry{key: key, includes: includes, cost: cost})
	c.usedBytes += cost
	return includes, nil
}

var snapshotCppIncludes = newCppIncludeCache(4 << 20)

func extractCppIncludes(source []byte) ([]cppInclude, error) {
	ex, _ := extract.For("cpp")
	result, err := ex.Extract(source)
	if err != nil {
		return nil, err
	}
	var includes []cppInclude
	for _, edge := range result.Edges {
		if edge.Kind == "includes" || edge.Kind == "includes_system" || edge.Kind == "includes_compiler_macro" || edge.Kind == "includes_compiler_macro_direct" {
			includes = append(includes, cppInclude{line: edge.Line, path: strings.Clone(edge.Raw), system: edge.Kind == "includes_system", compilerMacro: edge.Kind == "includes_compiler_macro" || edge.Kind == "includes_compiler_macro_direct", compilerMacroDirect: edge.Kind == "includes_compiler_macro_direct"})
		}
	}
	return includes, nil
}
