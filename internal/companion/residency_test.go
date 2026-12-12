package companion

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/neur0map/prowl/internal/modelcache"
)

func TestResidencyEvictionPreservesLiveModelAndAdmission(t *testing.T) {
	loader := NewLoader(Residency{MaxModels: 1, MaxBytes: 16 << 20, TTL: time.Minute})
	ctx := context.Background()
	leftPath, rightPath := tinyModel(t, 1), tinyModel(t, 2)
	left, err := loader.Open(ctx, leftPath)
	if err != nil {
		t.Fatal(err)
	}
	right, err := loader.Open(ctx, rightPath)
	if err != nil {
		t.Fatal(err)
	}
	if left.Model == right.Model {
		t.Fatal("different contents share a resident model")
	}
	if count, bytes := loader.Stats(); count != 1 || bytes > 16<<20 {
		t.Fatalf("residency exceeded: %d %d", count, bytes)
	}
	if _, err := left.Embed(ctx, []string{"the"}); err != nil {
		t.Fatalf("eviction invalidated live consumer: %v", err)
	}
	again, err := loader.Open(ctx, leftPath)
	if err != nil {
		t.Fatal(err)
	}
	if again.Model == left.Model {
		t.Fatal("evicted optional model stayed resident")
	}
	small := NewLoader(Residency{MaxBytes: 1024})
	if _, err := small.Open(ctx, leftPath); !errors.Is(err, ErrAdmission) {
		t.Fatalf("oversized resident model admitted: %v", err)
	}
	if count, _ := small.Stats(); count != 0 {
		t.Fatal("failed admission retained model")
	}
}

func TestResidencyContentIdentityIgnoresMutableFileMetadata(t *testing.T) {
	loader := NewLoader(Residency{MaxBytes: 16 << 20})
	path := tinyModel(t, 1)
	first, err := loader.Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	matrixPath := filepath.Join(path, matrixFile)
	before, err := os.Stat(matrixPath)
	if err != nil {
		t.Fatal(err)
	}
	changedPath := tinyModel(t, 2)
	changed, err := os.ReadFile(filepath.Join(changedPath, matrixFile))
	if err != nil {
		t.Fatal(err)
	}
	if int64(len(changed)) != before.Size() {
		t.Fatal("fixture must preserve file size")
	}
	if err := os.WriteFile(matrixPath, changed, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(matrixPath, before.ModTime(), before.ModTime()); err != nil {
		t.Fatal(err)
	}
	second, err := loader.Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	if first.EmbedModelID() == second.EmbedModelID() || first.Model == second.Model {
		t.Fatal("same-size/mtime replacement reused wrong model")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := loader.Open(ctx, path); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled resident hit: %v", err)
	}
}

func TestEvaluationCorpusSnapshotIncludesResearchAndKeepsLabelOrder(t *testing.T) {
	before := BuiltinCorpus()
	if err := before.Validate(); err != nil {
		t.Fatal(err)
	}
	digest := before.Digest()
	seen := map[string]bool{}
	for _, query := range before.Queries {
		seen[query.Kind] = true
	}
	for _, kind := range []string{KindCode, KindProse, KindResearch, KindMemory} {
		if !seen[kind] {
			t.Fatalf("evaluation omits %s retrieval", kind)
		}
	}
	before.Docs[0].Text = "mutated"
	before.Queries[0].Relevant[0] = "mutated"
	if after := BuiltinCorpus(); after.Digest() != digest {
		t.Fatal("evaluation corpus shared mutable slices across callers")
	}
}

func TestCompanionCacheProfileKeepsStoredVectorSpace(t *testing.T) {
	loader := NewLoader(Residency{MaxBytes: 16 << 20})
	base, err := loader.Open(context.Background(), tinyModel(t, 1))
	if err != nil {
		t.Fatal(err)
	}
	profile := base.WithCache(modelcache.Config{})
	if profile.EmbedModelID() != base.EmbedModelID() || profile.Info().Identity != base.Info().Identity {
		t.Fatal("owner cache profile changed the persisted vector space")
	}
	left, err := base.Embed(context.Background(), []string{"the"})
	if err != nil {
		t.Fatal(err)
	}
	right, err := profile.Embed(context.Background(), []string{"the"})
	if err != nil || !reflect.DeepEqual(left, right) {
		t.Fatalf("profile changed companion embeddings: %v %v %v", left, right, err)
	}
	if err := profile.ClearCaches(); err != nil {
		t.Fatal(err)
	}
	if profile.CacheStats().VectorEntries != 0 || base.CacheStats().VectorEntries == 0 {
		t.Fatal("profile clear affected the resident model's independent derived tier")
	}
}
