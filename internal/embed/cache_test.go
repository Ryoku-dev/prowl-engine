package embed

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/neur0map/prowl/internal/modelcache"
)

func cachedFixture(identity string) *Model {
	return &Model{vocab: map[string]int{"[UNK]": 0, "a": 1, "b": 2}, matrix: []float32{0, 0, 3, 0, 0, 4}, rows: 3, dim: 2, unkID: 0, maxChars: 100, identity: identity, vectors: newVectorCache(), tokens: newTokenCache()}
}

func TestStaticCacheWrongModelAndPreprocessingIsolation(t *testing.T) {
	a := cachedFixture("model-a@sha256")
	b := cachedFixture("model-b@sha256")
	b.matrix = []float32{0, 0, 0, 4, 3, 0}
	// Even a deliberately shared derived tier must not mix vector spaces.
	b.vectors, b.tokens = a.vectors, a.tokens
	av, err := a.Embed(context.Background(), []string{"a"})
	if err != nil {
		t.Fatal(err)
	}
	bv, err := b.Embed(context.Background(), []string{"a"})
	if err != nil {
		t.Fatal(err)
	}
	if !almost(av[0], []float32{1, 0}) || !almost(bv[0], []float32{0, 1}) {
		t.Fatalf("model collision: %v %v", av, bv)
	}
	a.maxTokens = 1
	probe := *a
	probe.maxTokens = 2
	one, err := a.tokenizeIDsContext(context.Background(), "a b")
	if err != nil {
		t.Fatal(err)
	}
	two, err := probe.tokenizeIDsContext(context.Background(), "a b")
	if err != nil || !reflect.DeepEqual(one, []int{1}) || !reflect.DeepEqual(two, []int{1, 2}) {
		t.Fatalf("tokenizer/window probe collision: %v %v %v", one, two, err)
	}
	if contentIdentity([]byte("matrix-a"), []byte("tokenizer")) == contentIdentity([]byte("matrix-b"), []byte("tokenizer")) {
		t.Fatal("model content not in identity")
	}
}

func TestStaticCacheDuplicateBatchOrderAndUnchangedOutput(t *testing.T) {
	m := cachedFixture("fixture@sha256")
	texts := []string{"b", "a b", "b", "a", "", "a b"}
	vectors, err := m.Embed(context.Background(), texts)
	if err != nil {
		t.Fatal(err)
	}
	for i, text := range texts {
		want, err := m.embedOneContext(context.Background(), text)
		if err != nil || !reflect.DeepEqual(vectors[i], want) {
			t.Fatalf("changed/order-dependent vector %d: %v != %v (%v)", i, vectors[i], want, err)
		}
	}
	vectors[0][1] = 99
	if vectors[2][1] != 1 {
		t.Fatal("duplicate results alias")
	}
	again, err := m.Embed(context.Background(), []string{"b"})
	if err != nil || again[0][1] != 1 {
		t.Fatal("consumer mutation poisoned retained vector")
	}
	ids, err := m.tokenizeIDsContext(context.Background(), "a b")
	if err != nil {
		t.Fatal(err)
	}
	ids[0] = 999
	againIDs, err := m.tokenizeIDsContext(context.Background(), "a b")
	if err != nil || !reflect.DeepEqual(againIDs, []int{1, 2}) {
		t.Fatalf("consumer mutation poisoned retained tokens: %v %v", againIDs, err)
	}
}

func TestStaticCacheAcceptsLargeOrderedWorkloadAndCanceledHits(t *testing.T) {
	m := cachedFixture("fixture@sha256")
	texts := make([]string, 2049)
	for i := range texts {
		if i%2 == 0 {
			texts[i] = "a"
		} else {
			texts[i] = "b"
		}
	}
	got, err := m.Embed(context.Background(), texts)
	if err != nil {
		t.Fatal(err)
	}
	for i, vector := range got {
		want := []float32{1, 0}
		if i%2 != 0 {
			want = []float32{0, 1}
		}
		if !almost(vector, want) {
			t.Fatalf("large batch reordered at %d: %v", i, vector)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if v, err := m.Embed(ctx, []string{"a"}); v != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("cached hit ignored cancellation: %v %v", v, err)
	}
}

func BenchmarkStaticQueryCache(b *testing.B) {
	text := strings.Repeat("a b ", 128)
	for _, cached := range []bool{false, true} {
		name := "uncached"
		if cached {
			name = "warm"
		}
		b.Run(name, func(b *testing.B) {
			m := cachedFixture("fixture@sha256")
			if !cached {
				m.vectors, m.tokens = nil, nil
			}
			if _, err := m.Embed(context.Background(), []string{text}); err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				if _, err := m.Embed(context.Background(), []string{text}); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// This opt-in microbenchmark uses the real pinned weights, without downloading
// anything or touching process-global caches. Parsing is outside the timed loop.
func BenchmarkBundledQueryCache(b *testing.B) {
	base, err := loadModel(bundledMatrix, bundledTokenizer)
	if err != nil {
		b.Fatal(err)
	}
	queries := []string{"where does request cancellation stop background indexing", "retain HTTP validators when documentation is unchanged", "recover exact cited source lines from research evidence", "recall the owner's reviewed memory without mixing worktrees"}
	for _, cached := range []bool{false, true} {
		name := "uncached"
		if cached {
			name = "warm"
		}
		b.Run(name, func(b *testing.B) {
			model := *base
			model.vectors, model.tokens = nil, nil
			if cached {
				model.vectors, model.tokens = newVectorCache(), newTokenCache()
			}
			if _, err := model.Embed(context.Background(), queries); err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				if _, err := model.Embed(context.Background(), queries); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func TestStaticCacheOwnerProfilesAndClearIsolation(t *testing.T) {
	model := cachedFixture("fixture@sha256")
	left, right := model.WithCache(modelcache.Config{}), model.WithCache(modelcache.Config{})
	ctx := context.Background()
	want, err := model.embedOneContext(ctx, "a b")
	if err != nil {
		t.Fatal(err)
	}
	got, err := left.Embed(ctx, []string{"a b"})
	if err != nil || !reflect.DeepEqual(got[0], want) {
		t.Fatalf("owner profile changed vector: %v %v", got, err)
	}
	if left.CacheStats().VectorEntries != 1 || right.CacheStats().VectorEntries != 0 || model.CacheStats().VectorEntries != 0 {
		t.Fatal("derived tiers leaked across owner profiles")
	}
	if _, err := right.Embed(ctx, []string{"b"}); err != nil {
		t.Fatal(err)
	}
	if err := left.ClearCaches(); err != nil {
		t.Fatal(err)
	}
	if left.CacheStats().VectorEntries != 0 || left.CacheStats().TokenEntries != 0 || right.CacheStats().VectorEntries != 1 {
		t.Fatal("clear crossed owner profile boundary")
	}
}
