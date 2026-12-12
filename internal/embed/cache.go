package embed

import (
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/neur0map/prowl/internal/modelcache"
)

func newVectorCache() *modelcache.Cache[[]float32] {
	return modelcache.New(modelcache.Config{MaxEntries: 1024, MaxBytes: 4 << 20, MaxFlights: 8, TTL: 5 * time.Minute}, modelcache.Codec[[]float32]{
		Clone: slices.Clone[[]float32], Size: func(v []float32) int64 { return int64(cap(v)) * 4 },
	})
}
func newTokenCache() *modelcache.Cache[[]int] {
	return modelcache.New(modelcache.Config{MaxEntries: 512, MaxBytes: 1 << 20, MaxFlights: 8, TTL: 5 * time.Minute}, modelcache.Codec[[]int]{
		Clone: slices.Clone[[]int], Size: func(v []int) int64 { return int64(cap(v)) * 8 },
	})
}
func (m *Model) cacheKey(operation, text string) modelcache.Key {
	preprocess := fmt.Sprintf("%s:chars=%d:tokens=%d:runes=%d", ModelName, m.maxChars, m.maxTokens, m.maxInputRunes)
	return modelcache.NewKey(m.identity, preprocess, operation, text)
}
func (m *Model) cachedVector(ctx context.Context, text string) ([]float32, error) {
	if m.vectors == nil {
		return m.embedOneContext(ctx, text)
	}
	return m.vectors.Get(ctx, m.cacheKey("embed", text), func(work context.Context) ([]float32, error) {
		return m.embedOneContext(work, text)
	})
}

// WithCache shares immutable weights while creating caller-owned derived tiers.
// Disk, if provided, stores only vectors; token IDs always remain memory-only.
// No model is loaded, downloaded or selected by this operation.
func (m *Model) WithCache(config modelcache.Config) *Model {
	copy := *m
	dim := m.dim
	copy.vectors = modelcache.New(config, modelcache.Codec[[]float32]{
		Clone: slices.Clone[[]float32],
		Size:  func(v []float32) int64 { return int64(cap(v)) * 4 },
		Encode: func(v []float32) ([]byte, error) {
			raw := make([]byte, len(v)*4)
			for i, value := range v {
				binary.LittleEndian.PutUint32(raw[i*4:], math.Float32bits(value))
			}
			return raw, nil
		},
		Decode: func(raw []byte) ([]float32, error) {
			if len(raw) != dim*4 {
				return nil, fmt.Errorf("embed: cached vector dimension mismatch")
			}
			vector := make([]float32, dim)
			for i := range vector {
				vector[i] = math.Float32frombits(binary.LittleEndian.Uint32(raw[i*4:]))
			}
			return vector, nil
		},
	})
	copy.tokens = modelcache.New(modelcache.Config{MaxEntries: 512, MaxBytes: 1 << 20, MaxFlights: config.MaxFlights, TTL: config.TTL, Allowed: func(ctx context.Context) bool {
		return (config.Allowed == nil || config.Allowed(ctx)) && (config.Disk == nil || config.Disk.Permits(ctx))
	}}, modelcache.Codec[[]int]{Clone: slices.Clone[[]int], Size: func(ids []int) int64 { return int64(cap(ids)) * 8 }})
	return &copy
}

// CacheUsage is retained derived storage, not weights or caller-owned results.
type CacheUsage struct {
	VectorEntries int   `json:"vector_entries"`
	TokenEntries  int   `json:"token_entries"`
	VectorBytes   int64 `json:"vector_bytes"`
	TokenBytes    int64 `json:"token_bytes"`
}

// CacheStats reports charged retained bytes, excluding weights and allocator overhead.
func (m *Model) CacheStats() CacheUsage {
	var usage CacheUsage
	if m.vectors != nil {
		usage.VectorEntries, usage.VectorBytes = m.vectors.Stats()
	}
	if m.tokens != nil {
		usage.TokenEntries, usage.TokenBytes = m.tokens.Stats()
	}
	return usage
}

// ClearCaches invalidates this profile's derived tiers and cancels its work.
// Other owner profiles sharing the same immutable weights are unaffected.
func (m *Model) ClearCaches() error {
	var err error
	if m.vectors != nil {
		err = m.vectors.Clear()
	}
	if m.tokens != nil {
		_ = m.tokens.Clear()
	}
	return err
}
