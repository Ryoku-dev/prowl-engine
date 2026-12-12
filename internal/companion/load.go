package companion

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/neur0map/prowl/internal/boundedio"
	"github.com/neur0map/prowl/internal/embed"
	"github.com/neur0map/prowl/internal/modelcache"
)

// Byte and shape limits for model files read from disk. They bound memory and
// parse work for a hostile or corrupt directory well above the largest catalog
// model (potion-retrieval-32M: 129 MB matrix, 1.5 MB tokenizer).
const (
	maxMatrixBytes    = 512 << 20
	maxTokenizerBytes = 16 << 20
	maxSmallJSONBytes = 64 << 10
	maxHeaderBytes    = 16 << 20
	maxRows           = 1 << 21
	maxDim            = 4096
)

var (
	// ErrNotInstalled reports a catalog model with no installed copy.
	ErrNotInstalled = errors.New("companion model not installed")
	// ErrHashMismatch reports model bytes that differ from their pinned hash.
	ErrHashMismatch = errors.New("companion model content does not match its pinned hash")
	// ErrNotLoadable reports a catalog entry that needs a neural runtime.
	ErrNotLoadable = errors.New("companion model needs a neural inference runtime Prowl does not embed")
	// ErrInvalidModel reports files that are not a supported Model2Vec static model.
	ErrInvalidModel = errors.New("not a supported Model2Vec static model")
)

// Info describes a loaded embedding model.
type Info struct {
	// Name is the catalog name matched by content hash, or "local" for a model
	// whose bytes match no catalog entry.
	Name string `json:"name"`
	// Identity keys stored vectors: it changes exactly when the model content
	// or Prowl's tokenizer/pooling engine changes, never with the path.
	Identity        string `json:"identity"`
	Source          string `json:"source"`
	Path            string `json:"path,omitempty"`
	Runtime         string `json:"runtime"`
	License         string `json:"license,omitempty"`
	Dim             int    `json:"dim"`
	Rows            int    `json:"rows"`
	MatrixDType     string `json:"matrix_dtype"`
	MatrixSHA256    string `json:"matrix_sha256,omitempty"`
	TokenizerSHA256 string `json:"tokenizer_sha256,omitempty"`
	SizeBytes       int64  `json:"size_bytes"`
	LoadNS          int64  `json:"load_ns"`
}

// Sources of a loaded model.
const (
	SourceBundled   = "bundled"
	SourceInstalled = "installed"
	SourcePath      = "path"
)

// Embedder is a loaded static model. It satisfies assist.Embedder, exposes
// Dim and EmbeddingWindows from the underlying engine, and reports a
// content-hash identity from EmbedModelID. It is read-only and safe for
// concurrent use.
type Embedder struct {
	*embed.Model
	info Info
}

// EmbedModelID is the content identity used to key stored vectors.
func (e *Embedder) EmbedModelID() string { return e.info.Identity }

// Info describes the loaded model.
func (e *Embedder) Info() Info { return e.info }

var (
	bundledOnce sync.Once
	bundledEmb  *Embedder
	bundledErr  error
)

// Bundled returns the model compiled into the binary, wrapped with its stored
// identity (embed.ModelName). It parses once per process.
func Bundled() (*Embedder, error) {
	bundledOnce.Do(func() {
		start := time.Now()
		m, err := embed.Load()
		if err != nil {
			bundledErr = err
			return
		}
		entry, _ := Lookup(bundledName)
		bundledEmb = &Embedder{Model: m, info: Info{
			Name:            bundledName,
			Identity:        embed.ModelName,
			Source:          SourceBundled,
			Runtime:         RuntimeStatic,
			License:         entry.License,
			Dim:             m.Dim(),
			Rows:            entry.Vocab,
			MatrixDType:     "I8",
			MatrixSHA256:    pinned(entry, matrixFile),
			TokenizerSHA256: pinned(entry, tokenizerFile),
			SizeBytes:       entry.SizeBytes(),
			LoadNS:          time.Since(start).Nanoseconds(),
		}}
	})
	return bundledEmb, bundledErr
}

func pinned(e Entry, name string) string {
	f, _ := e.file(name)
	return f.SHA256
}

// Open loads a companion model named by spec, which is one of:
//   - "bundled" or "potion-code-16M": the model compiled into the binary;
//   - a catalog name ("potion-base-8M"): its installed copy under ModelsHome,
//     verified against the pinned hashes;
//   - a local directory holding model.safetensors and tokenizer.json (an
//     explicit path: absolute, or starting with ".", "~", or containing a path
//     separator).
//
// Open never touches the network. Optional models use a bounded process-wide
// residency cache keyed by verified content, not mutable file metadata.
func Open(ctx context.Context, spec string) (*Embedder, error) {
	return defaultLoader.Open(ctx, spec)
}

// Open loads only explicitly selected, already installed static models.
func (loader *Loader) Open(ctx context.Context, spec string) (*Embedder, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return nil, errors.New("companion model spec is empty")
	}
	if strings.EqualFold(spec, SourceBundled) || strings.EqualFold(spec, bundledName) {
		return Bundled()
	}
	if entry, ok := Lookup(spec); ok {
		if entry.Runtime != RuntimeStatic {
			return nil, fmt.Errorf("%s: %w (%s)", entry.Name, ErrNotLoadable, entry.Note)
		}
		home, err := ModelsHome()
		if err != nil {
			return nil, err
		}
		dir := installDir(home, entry.Name)
		if _, err := os.Stat(filepath.Join(dir, manifestFile)); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil, fmt.Errorf("%s: %w; run 'prowl models install %s --accept-license'", entry.Name, ErrNotInstalled, entry.Name)
			}
			return nil, err
		}
		return loader.openDir(ctx, dir, SourceInstalled, &entry)
	}
	if !isPathSpec(spec) {
		return nil, fmt.Errorf("unknown companion model %q: not a catalog name ('prowl models list') or a directory path", spec)
	}
	dir, err := expandPath(spec)
	if err != nil {
		return nil, err
	}
	return loader.openDir(ctx, dir, SourcePath, nil)
}

func isPathSpec(spec string) bool {
	return filepath.IsAbs(spec) || strings.HasPrefix(spec, ".") || strings.HasPrefix(spec, "~") ||
		strings.ContainsRune(spec, '/') || strings.ContainsRune(spec, filepath.Separator)
}

func expandPath(spec string) (string, error) {
	if spec == "~" || strings.HasPrefix(spec, "~/") || strings.HasPrefix(spec, "~"+string(filepath.Separator)) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		spec = filepath.Join(home, spec[1:])
	}
	return filepath.Abs(spec)
}

// resolvedFile is a model file located through any symlinks (HuggingFace
// caches link snapshot names to content blobs) and stat'ed for admission bounds.
type resolvedFile struct {
	path string
	info os.FileInfo
}

func resolveFile(dir, name string) (resolvedFile, error) {
	real, err := filepath.EvalSymlinks(filepath.Join(dir, name))
	if err != nil {
		return resolvedFile{}, err
	}
	info, err := os.Stat(real)
	if err != nil {
		return resolvedFile{}, err
	}
	if !info.Mode().IsRegular() {
		return resolvedFile{}, fmt.Errorf("%s: %w", real, boundedio.ErrNonRegular)
	}
	return resolvedFile{path: real, info: info}, nil
}

// openResolved opens a resolved file descriptor-relative with no-follow
// semantics on the final component, so a swap between resolution and open
// cannot redirect the read to a link or special file.
func openResolved(path string) (*os.File, os.FileInfo, error) {
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return nil, nil, err
	}
	defer root.Close()
	f, err := boundedio.OpenRegularNoFollow(root, filepath.Base(path))
	if err != nil {
		return nil, nil, err
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	return f, info, nil
}

// readBounded reads a whole regular file of at most limit bytes into one
// exactly sized buffer and returns it with its SHA-256.
func readBounded(ctx context.Context, path string, limit int64) ([]byte, string, error) {
	f, info, err := openResolved(path)
	if err != nil {
		return nil, "", err
	}
	defer f.Close()
	size := info.Size()
	if size > limit {
		return nil, "", fmt.Errorf("%s: %w (%d > %d bytes)", path, boundedio.ErrTooLarge, size, limit)
	}
	buf := make([]byte, size)
	const chunk = 4 << 20
	for off := int64(0); off < size; {
		if err := ctx.Err(); err != nil {
			return nil, "", err
		}
		n, err := io.ReadFull(f, buf[off:min(off+chunk, size)])
		off += int64(n)
		if err != nil {
			return nil, "", fmt.Errorf("%s: %w", path, err)
		}
	}
	var probe [1]byte
	if n, _ := f.Read(probe[:]); n != 0 {
		return nil, "", fmt.Errorf("%s: file grew while reading", path)
	}
	sum := sha256.Sum256(buf)
	return buf, hex.EncodeToString(sum[:]), nil
}

// openDir loads the static model in dir. expect, when set, pins the bytes to a
// catalog entry and fails on any hash difference.
func (loader *Loader) openDir(ctx context.Context, dir, source string, expect *Entry) (*Embedder, error) {
	select {
	case loader.reads <- struct{}{}:
		defer func() { <-loader.reads }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	mf, err := resolveFile(dir, matrixFile)
	if err != nil {
		return nil, fmt.Errorf("companion model %s: %w", dir, err)
	}
	tf, err := resolveFile(dir, tokenizerFile)
	if err != nil {
		return nil, fmt.Errorf("companion model %s: %w", dir, err)
	}
	start := time.Now()
	if residencyBytes(mf.info.Size()+tf.info.Size(), 0)+96 > loader.maxBytes {
		return nil, ErrAdmission
	}
	if err := checkConfig(ctx, dir); err != nil {
		return nil, err
	}
	matrix, matrixSHA, err := readBounded(ctx, mf.path, maxMatrixBytes)
	if err != nil {
		return nil, err
	}
	tokenizer, tokenizerSHA, err := readBounded(ctx, tf.path, maxTokenizerBytes)
	if err != nil {
		return nil, err
	}
	if expect != nil {
		if want := pinned(*expect, matrixFile); want != matrixSHA {
			return nil, fmt.Errorf("%s %s: %w (sha256 %s, pinned %s); run 'prowl models install %s --accept-license --force'", expect.Name, matrixFile, ErrHashMismatch, matrixSHA, want, expect.Name)
		}
		if want := pinned(*expect, tokenizerFile); want != tokenizerSHA {
			return nil, fmt.Errorf("%s %s: %w (sha256 %s, pinned %s); run 'prowl models install %s --accept-license --force'", expect.Name, tokenizerFile, ErrHashMismatch, tokenizerSHA, want, expect.Name)
		}
	}
	key := modelcache.NewKey(matrixSHA, tokenizerSHA+engineTag(), "load-static", "")
	result, err := loader.cache.Get(ctx, key, func(work context.Context) (*Embedder, error) {
		shape, err := checkSafetensors(matrix)
		if err != nil {
			return nil, fmt.Errorf("companion model %s: %w", dir, err)
		}
		if residencyBytes(int64(len(matrix)+len(tokenizer)), shape.rows)+96 > loader.maxBytes {
			return nil, ErrAdmission
		}
		if err := checkTokenizer(tokenizer); err != nil {
			return nil, fmt.Errorf("companion model %s: %w", dir, err)
		}
		m, err := embed.LoadStatic(matrix, tokenizer)
		if err != nil {
			return nil, fmt.Errorf("companion model %s: %w: %w", dir, ErrInvalidModel, err)
		}
		if err := probe(work, m); err != nil {
			return nil, fmt.Errorf("companion model %s: %w", dir, err)
		}
		name, license := "local", ""
		if entry, ok := matchContent(matrixSHA, tokenizerSHA); ok {
			name, license = entry.Name, entry.License
		}
		e := &Embedder{Model: m, info: Info{
			Name:            name,
			Identity:        identity(name, matrixSHA, tokenizerSHA),
			Source:          source,
			Path:            dir,
			Runtime:         RuntimeStatic,
			License:         license,
			Dim:             shape.dim,
			Rows:            shape.rows,
			MatrixDType:     shape.dtype,
			MatrixSHA256:    matrixSHA,
			TokenizerSHA256: tokenizerSHA,
			SizeBytes:       int64(len(matrix) + len(tokenizer)),
			LoadNS:          time.Since(start).Nanoseconds(),
		}}
		return e, nil
	})
	if err != nil {
		return nil, err
	}
	result.info.Path = dir
	result.info.Source = source
	return result, nil
}

// identity derives the stored-vector key from content hashes plus the engine
// revision embedded in the bundled model name (tokenizer/windowing version),
// so a Prowl upgrade that changes tokenization re-embeds companion vectors too.
func identity(name, matrixSHA, tokenizerSHA string) string {
	h := sha256.Sum256([]byte("prowl-companion-v1\x00" + matrixSHA + "\x00" + tokenizerSHA))
	return "static:" + name + "@sha256:" + hex.EncodeToString(h[:]) + engineTag()
}

func engineTag() string {
	prefix := "static:" + bundledName
	if strings.HasPrefix(embed.ModelName, prefix) {
		return strings.TrimPrefix(embed.ModelName, prefix)
	}
	return ":engine=" + embed.ModelName
}

// checkConfig validates an optional config.json: when it names a model type it
// must be model2vec.
func checkConfig(ctx context.Context, dir string) error {
	cf, err := resolveFile(dir, configFile)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	raw, _, err := readBounded(ctx, cf.path, maxSmallJSONBytes)
	if err != nil {
		return err
	}
	var cfg struct {
		ModelType string `json:"model_type"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return fmt.Errorf("companion model %s: %w: config.json: %w", dir, ErrInvalidModel, err)
	}
	if cfg.ModelType != "" && cfg.ModelType != "model2vec" {
		return fmt.Errorf("companion model %s: %w: model_type %q", dir, ErrInvalidModel, cfg.ModelType)
	}
	return nil
}

// checkTokenizer accepts only a WordPiece tokenizer, the one the Go engine
// implements. A BPE vocabulary would parse but tokenize to the wrong rows.
func checkTokenizer(raw []byte) error {
	var doc struct {
		Model struct {
			Type string `json:"type"`
		} `json:"model"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return fmt.Errorf("%w: tokenizer.json: %w", ErrInvalidModel, err)
	}
	if doc.Model.Type != "WordPiece" {
		return fmt.Errorf("%w: tokenizer type %q (only WordPiece is supported)", ErrInvalidModel, doc.Model.Type)
	}
	return nil
}

type matrixShape struct {
	rows, dim int
	dtype     string
}

// checkSafetensors validates the safetensors header before the engine parses
// tensor bytes: a bounded header length, a 2-D embeddings tensor of supported
// dtype with sane positive dimensions, and data offsets inside the file.
func checkSafetensors(raw []byte) (matrixShape, error) {
	var shape matrixShape
	if len(raw) < 8 {
		return shape, fmt.Errorf("%w: safetensors too short", ErrInvalidModel)
	}
	hlen := binary.LittleEndian.Uint64(raw[:8])
	if hlen > maxHeaderBytes || hlen > uint64(len(raw)-8) {
		return shape, fmt.Errorf("%w: safetensors header length %d", ErrInvalidModel, hlen)
	}
	var header map[string]json.RawMessage
	if err := json.Unmarshal(raw[8:8+hlen], &header); err != nil {
		return shape, fmt.Errorf("%w: safetensors header: %w", ErrInvalidModel, err)
	}
	data := uint64(len(raw)) - 8 - hlen
	for name, rm := range header {
		if name == "__metadata__" {
			continue
		}
		var meta struct {
			DType   string   `json:"dtype"`
			Shape   []int64  `json:"shape"`
			Offsets []uint64 `json:"data_offsets"`
		}
		if err := json.Unmarshal(rm, &meta); err != nil {
			return shape, fmt.Errorf("%w: tensor %s: %w", ErrInvalidModel, name, err)
		}
		if len(meta.Offsets) != 2 || meta.Offsets[0] > meta.Offsets[1] || meta.Offsets[1] > data {
			return shape, fmt.Errorf("%w: tensor %s offsets out of range", ErrInvalidModel, name)
		}
		for _, d := range meta.Shape {
			if d <= 0 || d > maxRows {
				return shape, fmt.Errorf("%w: tensor %s shape %v", ErrInvalidModel, name, meta.Shape)
			}
		}
		if name != "embeddings" {
			continue
		}
		if len(meta.Shape) != 2 || meta.Shape[1] > maxDim {
			return shape, fmt.Errorf("%w: embeddings shape %v", ErrInvalidModel, meta.Shape)
		}
		if meta.DType != "F32" && meta.DType != "I8" {
			return shape, fmt.Errorf("%w: embeddings dtype %q", ErrInvalidModel, meta.DType)
		}
		shape = matrixShape{rows: int(meta.Shape[0]), dim: int(meta.Shape[1]), dtype: meta.DType}
	}
	if shape.rows == 0 {
		return shape, fmt.Errorf("%w: no embeddings tensor", ErrInvalidModel)
	}
	return shape, nil
}

// probe embeds a fixed sentence and requires a finite, unit-length vector, so
// a matrix of NaN/Inf or all zeros fails at load instead of poisoning ranking.
func probe(ctx context.Context, m *embed.Model) error {
	vecs, err := m.Embed(ctx, []string{"the quick brown fox reads configuration files"})
	if err != nil {
		return err
	}
	if len(vecs) != 1 || len(vecs[0]) != m.Dim() {
		return fmt.Errorf("%w: probe vector has wrong shape", ErrInvalidModel)
	}
	var norm float64
	for _, v := range vecs[0] {
		f := float64(v)
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return fmt.Errorf("%w: probe vector is not finite", ErrInvalidModel)
		}
		norm += f * f
	}
	if math.Abs(norm-1) > 1e-3 {
		return fmt.Errorf("%w: probe vector norm %.4f (want 1)", ErrInvalidModel, math.Sqrt(norm))
	}
	return nil
}
