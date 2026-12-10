package companion

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func tinyModel(t *testing.T, value float32) string {
	t.Helper()
	root := t.TempDir()
	header, err := json.Marshal(map[string]any{"embeddings": map[string]any{"dtype": "F32", "shape": []int{2, 2}, "data_offsets": []int{0, 16}}})
	if err != nil {
		t.Fatal(err)
	}
	raw := make([]byte, 8+len(header)+16)
	binary.LittleEndian.PutUint64(raw, uint64(len(header)))
	copy(raw[8:], header)
	for i := 0; i < 4; i++ {
		binary.LittleEndian.PutUint32(raw[8+len(header)+4*i:], math.Float32bits(value))
	}
	if err := os.WriteFile(filepath.Join(root, matrixFile), raw, 0600); err != nil {
		t.Fatal(err)
	}
	tokenizer := `{"normalizer":{"type":"BertNormalizer","lowercase":true,"strip_accents":true,"clean_text":true,"handle_chinese_chars":true},"pre_tokenizer":{"type":"BertPreTokenizer"},"model":{"type":"WordPiece","unk_token":"[UNK]","continuing_subword_prefix":"##","max_input_chars_per_word":100,"vocab":{"[UNK]":0,"the":1}}}`
	if err := os.WriteFile(filepath.Join(root, tokenizerFile), []byte(tokenizer), 0600); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestCompanionIdentityFollowsBytesNotDirectoryName(t *testing.T) {
	ctx := context.Background()
	left, err := Open(ctx, tinyModel(t, 1))
	if err != nil {
		t.Fatal(err)
	}
	same, err := Open(ctx, tinyModel(t, 1))
	if err != nil {
		t.Fatal(err)
	}
	changed, err := Open(ctx, tinyModel(t, 2))
	if err != nil {
		t.Fatal(err)
	}
	if left.EmbedModelID() != same.EmbedModelID() || left.EmbedModelID() == changed.EmbedModelID() {
		t.Fatal("companion identity is not keyed to exact model bytes")
	}
	vectors, err := left.Embed(ctx, []string{"the"})
	if err != nil {
		t.Fatal(err)
	}
	if len(vectors) != 1 || len(vectors[0]) != 2 || math.Abs(float64(vectors[0][0])-1/math.Sqrt2) > 0.0001 {
		t.Fatalf("invalid static embedding: %v", vectors)
	}
}

func TestCompanionRejectsNonFiniteWeightsAndWrongTokenizer(t *testing.T) {
	if _, err := Open(context.Background(), tinyModel(t, float32(math.NaN()))); err == nil {
		t.Fatal("NaN model accepted")
	}
	root := tinyModel(t, 1)
	if err := os.WriteFile(filepath.Join(root, tokenizerFile), []byte(`{"model":{"type":"BPE","vocab":{"the":0}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(context.Background(), root); err == nil {
		t.Fatal("unsupported tokenizer silently used as WordPiece")
	}
}

func TestInstallRequiresExplicitLicenseAndPinnedBytes(t *testing.T) {
	t.Setenv("PROWL_MODELS_HOME", filepath.Join(t.TempDir(), "models"))
	if _, err := Install(context.Background(), "potion-base-2M", InstallOptions{}); !errors.Is(err, ErrLicenseNotAccepted) {
		t.Fatalf("implicit download allowed: %v", err)
	}
	root := t.TempDir()
	err := writePinned(context.Background(), bytes.NewBufferString("wrong"), root, File{Name: "model.safetensors", Size: 5, SHA256: strings.Repeat("0", 64)}, nil)
	if err == nil {
		t.Fatal("unverified model content accepted")
	}
}

func TestReciprocalRankFusionDoesNotCountDuplicateVotes(t *testing.T) {
	fused := Fuse(60, []string{"a", "a", "b"}, []string{"b", "c"})
	if len(fused) != 3 || fused[0].ID != "b" {
		t.Fatalf("duplicated list entries distorted ranking: %+v", fused)
	}
}
