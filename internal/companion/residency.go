package companion

import (
	"errors"
	"time"

	"github.com/neur0map/prowl/internal/modelcache"
)

var ErrAdmission = errors.New("companion model exceeds optional residency byte limit")

// Residency limits the loader's retained optional models, not models still in
// use by a caller. Eviction drops only the loader reference; live models remain
// valid. The pinned bundled model is separate and is never evicted.
type Residency struct {
	MaxModels          int
	MaxBytes           int64
	MaxConcurrentLoads int
	TTL                time.Duration
}

type Loader struct {
	cache    *modelcache.Cache[*Embedder]
	reads    chan struct{}
	maxBytes int64
}

func NewLoader(limits Residency) *Loader {
	if limits.MaxModels <= 0 {
		limits.MaxModels = 2
	}
	if limits.MaxBytes <= 0 {
		limits.MaxBytes = 384 << 20
	}
	if limits.MaxConcurrentLoads <= 0 {
		limits.MaxConcurrentLoads = 2
	}
	if limits.TTL <= 0 {
		limits.TTL = 10 * time.Minute
	}
	cache := modelcache.New(modelcache.Config{MaxEntries: limits.MaxModels, MaxBytes: limits.MaxBytes, MaxFlights: limits.MaxConcurrentLoads, TTL: limits.TTL}, modelcache.Codec[*Embedder]{
		Clone: func(e *Embedder) *Embedder { copy := *e; return &copy },
		Size:  func(e *Embedder) int64 { return residencyBytes(e.info.SizeBytes, e.info.Rows) },
	})
	return &Loader{cache: cache, reads: make(chan struct{}, limits.MaxConcurrentLoads), maxBytes: limits.MaxBytes}
}

// Include decoded matrices, vocabulary/map overhead and the bounded per-model
// token/vector caches. This is a conservative admission estimate, not a heap measurement.
func residencyBytes(fileBytes int64, rows int) int64 {
	return 2*fileBytes + int64(rows)*256 + (6 << 20)
}

func (loader *Loader) Clear() error                              { return loader.cache.Clear() }
func (loader *Loader) Stats() (models int, estimatedBytes int64) { return loader.cache.Stats() }

var defaultLoader = NewLoader(Residency{})

// WithCache keeps the companion's stored-vector identity and provenance while
// isolating derived results for an explicit owner profile.
func (e *Embedder) WithCache(config modelcache.Config) *Embedder {
	copy := *e
	copy.Model = e.Model.WithCache(config)
	return &copy
}
