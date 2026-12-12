package application

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/neur0map/prowl/internal/assist"
	"github.com/neur0map/prowl/internal/boundedio"
	"github.com/neur0map/prowl/internal/brain"
	"github.com/neur0map/prowl/internal/companion"
	"github.com/neur0map/prowl/internal/embed"
	"github.com/neur0map/prowl/internal/learning"
	"github.com/neur0map/prowl/internal/modelcache"
	"github.com/neur0map/prowl/internal/workspace"
)

// ModelCacheOptions opts into an encrypted vector tier. Key is caller-managed,
// exactly 32 bytes, and never persisted. Tokens always remain memory-only.
type ModelCacheOptions struct {
	Directory string
	Key       []byte
}
type modelCacheKey struct{}

func WithModelCache(ctx context.Context, options ModelCacheOptions) context.Context {
	options.Key = append([]byte(nil), options.Key...)
	return context.WithValue(ctx, modelCacheKey{}, options)
}

func modelCacheOptions(ctx context.Context) (ModelCacheOptions, error) {
	if options, ok := ctx.Value(modelCacheKey{}).(ModelCacheOptions); ok {
		return options, validateModelCache(options)
	}
	directory, keyPath := os.Getenv("PROWL_MODEL_CACHE_DIR"), os.Getenv("PROWL_MODEL_CACHE_KEY_FILE")
	if directory == "" && keyPath == "" {
		return ModelCacheOptions{}, nil
	}
	if directory == "" || !filepath.IsAbs(keyPath) {
		return ModelCacheOptions{}, fmt.Errorf("encrypted model cache requires PROWL_MODEL_CACHE_DIR and an absolute PROWL_MODEL_CACHE_KEY_FILE")
	}
	root, err := os.OpenRoot(filepath.VolumeName(keyPath) + string(filepath.Separator))
	if err != nil {
		return ModelCacheOptions{}, fmt.Errorf("open private model cache key: %w", err)
	}
	defer root.Close()
	file, err := boundedio.OpenRegularNoFollow(root, strings.TrimPrefix(strings.TrimPrefix(keyPath, filepath.VolumeName(keyPath)), string(filepath.Separator)))
	if err != nil {
		return ModelCacheOptions{}, fmt.Errorf("open private model cache key: %w", err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return ModelCacheOptions{}, err
	}
	if info.Mode().Perm()&0077 != 0 {
		return ModelCacheOptions{}, fmt.Errorf("model cache key file must be owner-only")
	}
	key, err := boundedio.ReadAllContext(ctx, file, 32)
	if err != nil {
		return ModelCacheOptions{}, fmt.Errorf("read private model cache key: %w", err)
	}
	options := ModelCacheOptions{Directory: directory, Key: key}
	return options, validateModelCache(options)
}

func validateModelCache(o ModelCacheOptions) error {
	if o.Directory == "" && len(o.Key) == 0 {
		return nil
	}
	if !filepath.IsAbs(o.Directory) || len(o.Key) != 32 {
		return fmt.Errorf("encrypted model cache requires an absolute private directory and exactly 32 key bytes")
	}
	return nil
}

var optionalModels = companion.NewLoader(companion.Residency{MaxModels: 2, MaxBytes: 384 << 20, MaxConcurrentLoads: 2, TTL: 10 * time.Minute})
var modelOwners = struct {
	sync.Mutex
	managers map[*modelProfiles]bool
}{managers: make(map[*modelProfiles]bool)}

type cachedModel interface {
	assist.Embedder
	EmbedModelID() string
	CacheStats() embed.CacheUsage
	ClearCaches() error
}
type modelProfile struct {
	model    cachedModel
	disk     *modelcache.Disk
	alive    atomic.Bool
	used     time.Time
	session  string
	revision int64
}
type modelProfiles struct {
	mu       sync.Mutex
	state    *workspace.Workspace
	options  ModelCacheOptions
	profiles map[string]*modelProfile
	closed   bool
}

func newModelProfiles(ctx context.Context, state *workspace.Workspace) (*modelProfiles, error) {
	options, err := modelCacheOptions(ctx)
	if err != nil {
		return nil, err
	}
	options.Key = append([]byte(nil), options.Key...)
	p := &modelProfiles{state: state, options: options, profiles: make(map[string]*modelProfile)}
	modelOwners.Lock()
	modelOwners.managers[p] = true
	modelOwners.Unlock()
	return p, nil
}

type modelAdmissionKey struct{}
type modelAdmission struct {
	profiles *modelProfiles
	session  string
	revision int64
	allowed  bool
}

// Read live policy once at each batch boundary, never inside token loops.
// A failed lookup denies reuse and retention; local computation on the caller's
// already supplied input remains uncached under modelcache's existing contract.
func modelPolicy(ctx context.Context, state *workspace.Workspace) (int64, bool) {
	if ctx.Err() != nil {
		return 0, false
	}
	cfg, err := learning.LoadConfigContext(ctx, filepath.Join(state.Path, "learning.toml"))
	if err != nil || !cfg.Enabled {
		return 0, false
	}
	project, err := workspace.WorktreeInfoContext(ctx, state.ProjectID, state.WorktreeID)
	if err != nil {
		return 0, false
	}
	return project.PolicyRevision, project.Available && project.Root == state.Root && project.Policy.MemoryEnabled && !project.Policy.Sensitive && !project.Policy.Excluded
}

func modelDiskScope(state *workspace.Workspace, session, model string) string {
	// Length framing avoids collisions between arbitrary exact session IDs.
	return fmt.Sprintf("model-profile-v1/%s/%s/%d:%s/%s", state.ProjectID, state.WorktreeID, len(session), session, model)
}

func (p *modelProfiles) wrap(base assist.Embedder) assist.Embedder {
	// Window probes retain no tokens or vectors, so per-file splitting needs
	// neither a policy lookup nor a persistent/cache admission.
	noCache := modelcache.Config{Allowed: func(context.Context) bool { return false }}
	var windows cachedModel
	switch model := base.(type) {
	case *embed.Model:
		windows = model.WithCache(noCache)
	case *companion.Embedder:
		windows = model.WithCache(noCache)
	default:
		return base // Explicit host embedders retain their host contract.
	}
	return &ownerEmbedder{base: base, windows: windows, profiles: p}
}

func (p *modelProfiles) profile(ctx context.Context, base assist.Embedder) (cachedModel, error) {
	identity := base.(interface{ EmbedModelID() string }).EmbedModelID()
	session := SessionID(ctx)
	key := modelDiskScope(p.state, session, identity)
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil, os.ErrClosed
	}
	now := time.Now()
	for key, entry := range p.profiles {
		if now.Sub(entry.used) >= 5*time.Minute {
			entry.alive.Store(false)
			if entry.disk != nil {
				_ = entry.disk.Close()
			}
			delete(p.profiles, key)
		}
	}
	admission, _ := ctx.Value(modelAdmissionKey{}).(modelAdmission)
	if entry := p.profiles[key]; entry != nil {
		if entry.revision == admission.revision {
			entry.used = now
			return entry.model, nil
		}
		entry.alive.Store(false)
		if entry.disk != nil {
			_ = entry.disk.Close()
		}
		delete(p.profiles, key)
	}
	if len(p.profiles) >= 16 {
		var oldest string
		for candidate, entry := range p.profiles {
			if oldest == "" || entry.used.Before(p.profiles[oldest].used) {
				oldest = candidate
			}
		}
		entry := p.profiles[oldest]
		entry.alive.Store(false)
		if entry.disk != nil {
			_ = entry.disk.Close()
		}
		delete(p.profiles, oldest)
	}
	entry := &modelProfile{used: now, session: session, revision: admission.revision}
	entry.alive.Store(true)
	allowed := func(ctx context.Context) bool {
		a, _ := ctx.Value(modelAdmissionKey{}).(modelAdmission)
		return entry.alive.Load() && a.profiles == p && a.session == session && a.revision == entry.revision && a.allowed
	}
	config := modelcache.Config{MaxEntries: 512, MaxBytes: 2 << 20, MaxFlights: 8, TTL: 5 * time.Minute, Allowed: allowed}
	if p.options.Directory != "" && allowed(ctx) {
		keyHash := hmac.New(sha256.New, p.options.Key)
		fmt.Fprintf(keyHash, "model-policy-v1/%d", admission.revision)
		disk, err := modelcache.OpenDisk(ctx, modelcache.DiskOptions{Directory: p.options.Directory, Scope: modelDiskScope(p.state, session, ""), Key: keyHash.Sum(nil), Allowed: allowed, MaxEntries: 512, MaxBytes: 8 << 20, TTL: 5 * time.Minute})
		if err != nil {
			return nil, err
		}
		entry.disk, config.Disk = disk, disk
	}
	switch model := base.(type) {
	case *embed.Model:
		entry.model = model.WithCache(config)
	case *companion.Embedder:
		entry.model = model.WithCache(config)
	}
	p.profiles[key] = entry
	return entry.model, nil
}

func (p *modelProfiles) close() error {
	modelOwners.Lock()
	delete(modelOwners.managers, p)
	modelOwners.Unlock()
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed = true
	var err error
	for key, entry := range p.profiles {
		entry.alive.Store(false)
		if entry.disk != nil {
			err = errors.Join(err, entry.disk.Close())
		}
		delete(p.profiles, key)
	}
	clear(p.options.Key)
	return err
}

type ownerEmbedder struct {
	base     assist.Embedder
	windows  cachedModel
	profiles *modelProfiles
}

func (e *ownerEmbedder) EmbedModelID() string {
	return e.base.(interface{ EmbedModelID() string }).EmbedModelID()
}
func (e *ownerEmbedder) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	ctx = WithSession(ctx, SessionID(ctx))
	revision, allowed := modelPolicy(ctx, e.profiles.state)
	ctx = context.WithValue(ctx, modelAdmissionKey{}, modelAdmission{profiles: e.profiles, session: SessionID(ctx), revision: revision, allowed: allowed})
	model, err := e.profiles.profile(ctx, e.base)
	if err != nil {
		return nil, err
	}
	vectors, err := model.Embed(ctx, texts)
	if err != nil || !allowed {
		return vectors, err
	}
	currentRevision, currentAllowed := modelPolicy(ctx, e.profiles.state)
	if !currentAllowed || currentRevision != revision {
		_ = model.ClearCaches()
		return nil, brain.ErrPolicy
	}
	return vectors, nil
}
func (e *ownerEmbedder) EmbeddingWindows(ctx context.Context, text string) ([]assist.TextWindow, error) {
	if model, ok := e.windows.(interface {
		EmbeddingWindows(context.Context, string) ([]assist.TextWindow, error)
	}); ok {
		return model.EmbeddingWindows(ctx, text)
	}
	return nil, nil
}

func clearModelDisk(ctx context.Context, options ModelCacheOptions, state *workspace.Workspace, session string) error {
	scope := modelDiskScope(state, session, "")
	hash := sha256.Sum256([]byte(scope))
	_, err := os.Lstat(filepath.Join(options.Directory, hex.EncodeToString(hash[:])))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	// Explicit deletion remains available with retention disabled. This callback
	// permits deletion only; no cached bytes are read or fed to a model.
	disk, err := modelcache.OpenDisk(ctx, modelcache.DiskOptions{Directory: options.Directory, Scope: scope, Key: options.Key, Allowed: func(ctx context.Context) bool { return ctx.Err() == nil }, MaxEntries: 512, MaxBytes: 8 << 20, TTL: 5 * time.Minute})
	if err != nil {
		return err
	}
	defer disk.Close()
	return disk.Clear()
}

// ModelCacheStatus is local-process derived data, never a remote process/RSS
// report. Disk limits apply per exact owner/session scope.
type ModelCacheStatus struct {
	Owner                  brain.Owner `json:"owner"`
	SessionID              string      `json:"session_id,omitempty"`
	Profiles               int         `json:"profiles"`
	Vectors                int         `json:"vector_entries"`
	Tokens                 int         `json:"token_entries"`
	ChargedBytes           int64       `json:"charged_bytes"`
	OptionalModels         int         `json:"optional_models"`
	OptionalEstimatedBytes int64       `json:"optional_estimated_bytes"`
	DiskConfigured         bool        `json:"disk_configured"`
	DiskScope              string      `json:"disk_scope,omitempty"`
	Lifetime               string      `json:"lifetime"`
	Cleared                bool        `json:"cleared,omitempty"`
}

func ManageModelCache(ctx context.Context, start string, clearCache bool) (ModelCacheStatus, error) {
	state, err := ResolveBrainWorkspace(ctx, start)
	if err != nil {
		return ModelCacheStatus{}, err
	}
	options, err := modelCacheOptions(ctx)
	if err != nil {
		return ModelCacheStatus{}, err
	}
	out := ModelCacheStatus{Owner: brainOwner(state), SessionID: SessionID(ctx), DiskConfigured: options.Directory != "", Lifetime: "RAM statistics and clear cover application-managed profiles and optional residency in this process only, not host-provided embedders or separate companion loaders; one-shot CLI RAM ends at exit. Caller-held model weights may outlive loader eviction. Encrypted disk is optional, bounded per owner/session scope, and is not a KV-compute cache. Other running processes are not stopped and can refill disk after clear."}
	modelOwners.Lock()
	defer modelOwners.Unlock()
	for manager := range modelOwners.managers {
		if brainOwner(manager.state) != out.Owner {
			continue
		}
		manager.mu.Lock()
		for key, entry := range manager.profiles {
			if entry.session != out.SessionID {
				continue
			}
			if clearCache {
				entry.alive.Store(false)
				if err := entry.model.ClearCaches(); err != nil {
					manager.mu.Unlock()
					return out, err
				}
				if entry.disk != nil {
					_ = entry.disk.Close()
				}
				delete(manager.profiles, key)
				continue
			}
			usage := entry.model.CacheStats()
			out.Profiles++
			out.Vectors += usage.VectorEntries
			out.Tokens += usage.TokenEntries
			out.ChargedBytes += usage.VectorBytes + usage.TokenBytes
		}
		manager.mu.Unlock()
	}
	if clearCache {
		if err := optionalModels.Clear(); err != nil {
			return out, err
		}
		out.Cleared = true
	}
	out.OptionalModels, out.OptionalEstimatedBytes = optionalModels.Stats()
	if options.Directory != "" {
		// All model keys share one bounded exact owner/session disk scope.
		scope := modelDiskScope(state, out.SessionID, "")
		hash := sha256.Sum256([]byte(scope))
		out.DiskScope = hex.EncodeToString(hash[:])
		if clearCache {
			if err := clearModelDisk(ctx, options, state, out.SessionID); err != nil {
				return out, err
			}
		}
	}
	return out, nil
}
