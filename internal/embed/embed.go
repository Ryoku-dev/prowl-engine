// Package embed is prowl's in-process semantic embedder. It runs a static
// (Model2Vec-style) sentence embedding model in pure Go -- tokenize, look up a
// vector per token, mean-pool, L2-normalize -- with no daemon, no GPU, and no
// API key. This is what makes semantic vector search always-on in every repo an
// agent touches: unlike an Ollama model or a cloud API, the embedder is part of
// the binary's behavior and needs nothing installed.
//
// The model (minishlab/potion-code-16M, a code-tuned static model distilled from
// bge-base-en-v1.5) is compiled into the binary; see bundle.go. There is no
// download or network path; derived token/vector caches stay in bounded memory.
// Embedding quality is far below a large
// neural model but far above lexical FTS: it captures meaning, so "how do I
// refresh the widget" finds RefreshWidget even with no shared tokens. It is also
// ~14x faster per chunk than a remote Ollama embed model, which is what keeps the
// first semantic index on a large repo to minutes instead of half an hour.
package embed

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/neur0map/prowl/internal/assist"
	"github.com/neur0map/prowl/internal/modelcache"
)

// ModelName identifies the embedder in the store's vector metadata, so switching
// embedding backends (e.g. to a local Ollama model) triggers a clean re-embed.
const ModelName = "static:potion-code-16M:tokenizer-v2:windows-v1"

func contentIdentity(matrix, tokenizer []byte) string {
	a, b := sha256.Sum256(matrix), sha256.Sum256(tokenizer)
	h := sha256.New()
	h.Write([]byte(ModelName))
	h.Write(a[:])
	h.Write(b[:])
	return "static:sha256:" + hex.EncodeToString(h.Sum(nil)) + ":" + ModelName
}

// Model is a loaded static embedder: a WordPiece vocabulary, a token->vector
// lookup matrix, optional per-token weights (for weighted mean-pooling), an
// optional token->row mapping, and the pooling parameters. It is read-only after
// loading and safe for concurrent use.
type Model struct {
	vocab         map[string]int
	matrix        []float32 // row-major [rows*dim], float32 models
	quant         []int8    // row-major [rows*dim], int8 models
	scales        []float32 // len rows, dequantization scale per row (int8 models)
	weights       []float64 // per-token weights, or nil (unweighted mean)
	mapping       []int     // token->row map, or nil (identity)
	rows          int
	dim           int
	unkID         int
	maxChars      int
	maxTokens     int
	maxInputRunes int
	identity      string
	vectors       *modelcache.Cache[[]float32]
	tokens        *modelcache.Cache[[]int]
}

// Dim returns the embedding dimensionality.
func (m *Model) Dim() int { return m.dim }

// EmbedModelID reports the stable identity used to key stored vectors.
func (m *Model) EmbedModelID() string { return m.identity }

// EmbeddingWindows tiles the source with UTF-8 byte ranges small enough for
// the bundled tokenizer. The tokenizer is probed one token past its limit so
// the index never silently treats a truncated suffix as embedded.
func (m *Model) EmbeddingWindows(ctx context.Context, text string) ([]assist.TextWindow, error) {
	var windows []assist.TextWindow
	probe := *m
	if probe.maxTokens > 0 {
		probe.maxTokens++
	}
	windowBytes := 2048
	if m.maxInputRunes > 0 {
		windowBytes = min(windowBytes, m.maxInputRunes)
	}
	for start := 0; start < len(text); {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		end := min(start+windowBytes, len(text))
		for end < len(text) && !utf8.RuneStart(text[end]) {
			end--
		}
		if end == start {
			_, size := utf8.DecodeRuneInString(text[start:])
			end = start + size
		}
		ids, err := probe.tokenizeIDsContext(ctx, text[start:end])
		if err != nil {
			return nil, err
		}
		if m.maxTokens > 0 && len(ids) > m.maxTokens {
			low, high := start, end
			for high-low > 1 {
				mid := (low + high) / 2
				for mid > low && !utf8.RuneStart(text[mid]) {
					mid--
				}
				if mid == low {
					break
				}
				ids, err := probe.tokenizeIDsContext(ctx, text[start:mid])
				if err != nil {
					return nil, err
				}
				if len(ids) <= m.maxTokens {
					low = mid
				} else {
					high = mid
				}
			}
			end = low
			if end == start {
				_, size := utf8.DecodeRuneInString(text[start:])
				end = start + size
			}
		}
		if line := strings.LastIndexByte(strings.TrimRight(text[start:end], " \t\r\n"), '\n'); end-start > 512 && line >= (end-start)/2 && start+line+1 < end && strings.TrimSpace(text[start+line+1:end]) != "" {
			end = start + line + 1
		}
		windows = append(windows, assist.TextWindow{Start: start, End: end})
		start = end
	}
	return windows, nil
}

// Embed returns one L2-normalized vector per input text, in the supplied order.
// Work is streamed one text at a time; large caller batches do not create a
// parallel work queue or padding/sorting copies. Only the required output scales
// with batch length.
func (m *Model) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	out := make([][]float32, len(texts))
	for i, t := range texts {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		vector, err := m.cachedVector(ctx, t)
		if err != nil {
			return nil, err
		}
		out[i] = vector
	}
	return out, nil
}

// embedOne tokenizes text, pools the token vectors (a weighted mean when the
// model carries per-token weights, else a plain mean), and L2-normalizes the
// result (matching the potion model's normalize=true). Accumulation is float64
// to match the reference. Empty or fully-filtered text yields a zero vector.
func (m *Model) embedOne(text string) []float32 {
	out, _ := m.embedOneContext(context.Background(), text)
	return out
}

func (m *Model) embedOneContext(ctx context.Context, text string) ([]float32, error) {
	if m.maxInputRunes > 0 && len(text) > m.maxInputRunes {
		count := 0
		for index := range text {
			if count == m.maxInputRunes {
				text = text[:index]
				break
			}
			count++
			if count%4096 == 0 {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
			}
		}
	}
	ids, err := m.tokenizeIDsContext(ctx, text)
	if err != nil {
		return nil, err
	}
	out := make([]float32, m.dim)
	if len(ids) == 0 {
		return out, nil
	}
	acc := make([]float64, m.dim)
	var wsum float64
	for i, id := range ids {
		if i%128 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		if id == m.unkID || id < 0 || id >= m.rows {
			continue
		}
		row := id
		if m.mapping != nil {
			row = m.mapping[id]
		}
		w := 1.0
		if m.weights != nil {
			w = m.weights[id]
		}
		off := row * m.dim
		if m.quant != nil {
			// Folding the row's dequantization scale into the pooling weight keeps
			// the inner loop identical to the float32 path: one multiply-add per
			// dimension, no extra work for storing the matrix as int8.
			qw := w * float64(m.scales[row])
			for j := range m.dim {
				acc[j] += qw * float64(m.quant[off+j])
			}
		} else {
			for j := range m.dim {
				acc[j] += w * float64(m.matrix[off+j])
			}
		}
		wsum += w
	}
	if wsum == 0 {
		return out, nil
	}
	var sum float64
	for j := range acc {
		acc[j] /= wsum
		sum += acc[j] * acc[j]
	}
	inv := 1.0
	if sum > 0 {
		inv = 1 / math.Sqrt(sum)
	}
	for j := range acc {
		out[j] = float32(acc[j] * inv)
	}
	return out, nil
}

// loadModel builds a Model from safetensors bytes and HuggingFace tokenizer.json
// bytes.
func loadModel(matrixBytes, tokenizerBytes []byte) (*Model, error) {
	st, err := loadSafetensors(matrixBytes)
	if err != nil {
		return nil, err
	}
	vocab, unkID, maxChars, maxTokens, err := loadTokenizer(tokenizerBytes)
	if err != nil {
		return nil, err
	}
	if len(vocab) != st.rows {
		return nil, fmt.Errorf("embed: vocab size %d != matrix rows %d", len(vocab), st.rows)
	}
	lengths := make([]int, 0, len(vocab))
	for token := range vocab {
		lengths = append(lengths, utf8.RuneCountInString(token))
	}
	sort.Ints(lengths)
	median := lengths[len(lengths)/2]
	if len(lengths)%2 == 0 {
		median = (median + lengths[len(lengths)/2-1]) / 2
	}
	return &Model{
		identity:      contentIdentity(matrixBytes, tokenizerBytes),
		vectors:       newVectorCache(),
		tokens:        newTokenCache(),
		vocab:         vocab,
		matrix:        st.matrix,
		quant:         st.quant,
		scales:        st.scales,
		weights:       st.weights,
		mapping:       st.mapping,
		rows:          st.rows,
		dim:           st.dim,
		unkID:         unkID,
		maxChars:      maxChars,
		maxTokens:     maxTokens,
		maxInputRunes: maxTokens * median,
	}, nil
}

// loadTokenizer extracts the WordPiece vocabulary and parameters from HuggingFace
// tokenizer.json bytes.
func loadTokenizer(raw []byte) (vocab map[string]int, unkID, maxChars, maxTokens int, err error) {
	const path = "tokenizer"
	var doc struct {
		Truncation *struct {
			Direction string `json:"direction"`
			MaxLength int    `json:"max_length"`
		} `json:"truncation"`
		Model struct {
			Vocab             map[string]int `json:"vocab"`
			UnkToken          string         `json:"unk_token"`
			MaxInputCharsWord *int           `json:"max_input_chars_per_word"`
		} `json:"model"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, 0, 0, 0, fmt.Errorf("tokenizer %s: %w", path, err)
	}
	if len(doc.Model.Vocab) == 0 {
		return nil, 0, 0, 0, fmt.Errorf("tokenizer %s: empty vocab", path)
	}
	unk := doc.Model.UnkToken
	if unk == "" {
		unk = "[UNK]"
	}
	id, ok := doc.Model.Vocab[unk]
	if !ok {
		return nil, 0, 0, 0, fmt.Errorf("tokenizer %s: unk token %q not in vocab", path, unk)
	}
	maxChars = 100
	if doc.Model.MaxInputCharsWord != nil && *doc.Model.MaxInputCharsWord > 0 {
		maxChars = *doc.Model.MaxInputCharsWord
	}
	if doc.Truncation != nil {
		if doc.Truncation.Direction != "Right" || doc.Truncation.MaxLength <= 0 {
			return nil, 0, 0, 0, fmt.Errorf("tokenizer %s: unsupported truncation", path)
		}
		maxTokens = doc.Truncation.MaxLength
	}
	return doc.Model.Vocab, id, maxChars, maxTokens, nil
}
