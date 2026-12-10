package embed

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
)

// tokModel loads only the tokenizer (no matrix) for tokenization tests, from the
// binary-bundled tokenizer bytes.
func tokModel(t *testing.T) *Model {
	t.Helper()
	vocab, unk, maxChars, maxTokens, err := loadTokenizer(bundledTokenizer)
	if err != nil {
		t.Fatal(err)
	}
	return &Model{vocab: vocab, unkID: unk, maxChars: maxChars, maxTokens: maxTokens}
}

func TestWordPieceUnicodeLimitAndNormalization(t *testing.T) {
	m := &Model{vocab: map[string]int{"é": 7, "##é": 8}, unkID: 1, maxChars: 2}
	for _, tc := range []struct {
		word string
		want []int
	}{
		{"éé", []int{7, 8}},
		{strings.Repeat("é", 10000), []int{1}},
	} {
		var got []int
		m.wordpiece(tc.word, &got)
		if !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("wordpiece(%q) = %v, want %v", tc.word[:min(len(tc.word), 8)], got, tc.want)
		}
	}

	// Long combining sequences exercise normalization's streaming boundaries.
	input := "CAFÉ " + strings.Repeat("e\u0301", 4097) + " 中文!"
	want := "cafe " + strings.Repeat("e", 4097) + "  中  文 !"
	got, err := normalizeTextContext(context.Background(), input)
	if err != nil || got != want {
		t.Fatalf("normalized Unicode mismatch: err=%v, got length=%d, want length=%d", err, len(got), len(want))
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := normalizeTextContext(ctx, input); !errors.Is(err, context.Canceled) {
		t.Fatalf("normalize canceled context: %v", err)
	}
}

func TestNormalizeUsesReferenceUnicodeVersion(t *testing.T) {
	for _, text := range []string{"\U000105c9", "\U00011383", "\U00011938", "\U00016122", "\U00016d68"} {
		if got := normalizeText(text); got != text {
			t.Errorf("normalize %U = %U, want unchanged", []rune(text), []rune(got))
		}
	}
}

// TestWordPieceMatchesReference pins the Go tokenizer to the exact token IDs the
// HuggingFace tokenizer produces (add_special_tokens=False) for the potion
// model. Since the embedding is a mean of these tokens' rows in the identical
// safetensors matrix, matching IDs means matching vectors -- this is the load-
// bearing fidelity check for the whole embedder.
func TestWordPieceMatchesReference(t *testing.T) {
	m := tokModel(t)
	cases := []struct {
		text string
		ids  []int
	}{
		{"refresh the ai usage widget", []int{29711, 999, 8935, 7195, 29728}},
		{"How do I refresh the widget?", []int{1132, 1082, 48, 29711, 999, 29728, 32}},
		{"banana", []int{14215}},
		{"the quick brown fox", []int{999, 3251, 1832, 3422}},
		{"RefreshWidget()  // re-reads cache", []int{29711, 8151, 23294, 9, 10, 16, 16, 1131, 14, 8634, 16056}},
		{"hello, world!", []int{6595, 13, 1091, 2}},
		{"CamelCaseIdentifier", []int{33245, 4181, 15781, 7876, 1124}},
		{"snake_case_name", []int{6491, 38, 1556, 38, 1174}},
		{"don't  über  café", []int{1126, 8, 59, 18172, 6671}},
		{"[UNK]", []int{1}},
		{"x[UNK]y", []int{63, 1, 64}},
		{"[unk]", []int{34, 42277, 36}},
		{"([PAD])", []int{9, 0, 10}},
		{"x[PAD]y", []int{63, 34, 10690, 36, 64}},
		{"[pad]!", []int{0, 2}},
		{"a⹜b", []int{1}},
		{"a᷶b", []int{1}},
		{"a\U0002b820b", []int{1}},
		{"a\U0002b920b", []int{40, 1, 41}},
		{"a\u0378b", []int{1}},
	}
	for _, c := range cases {
		got := m.tokenizeIDs(c.text)
		if !reflect.DeepEqual(got, c.ids) {
			t.Errorf("tokenize(%q)\n  got  %v\n  want %v", c.text, got, c.ids)
		}
	}
}

func TestWordPieceHonorsBundledTokenizerTruncation(t *testing.T) {
	m := tokModel(t)
	got := m.tokenizeIDs(strings.Repeat("hello ", 512) + "world")
	if len(got) != 512 {
		t.Fatalf("token count = %d, want the bundled tokenizer's 512-token limit", len(got))
	}
	for i, id := range got {
		if id != 6595 {
			t.Fatalf("token %d = %d, want hello (6595)", i, id)
		}
	}
	model, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	vectors, err := model.Embed(context.Background(), []string{strings.Repeat("hello ", 512), strings.Repeat("hello ", 512) + "world"})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(vectors[0], vectors[1]) {
		t.Fatal("truncated suffix changed the embedding")
	}
}

// TestWordPieceUnknown covers the unsegmentable-word path.
func TestWordPieceUnknown(t *testing.T) {
	m := tokModel(t)
	// A run of a character with no vocab entry collapses to the unknown token.
	got := m.tokenizeIDs("\u0800\u0800\u0800")
	if len(got) != 1 || got[0] != m.unkID {
		t.Fatalf("unknown word = %v, want [%d]", got, m.unkID)
	}
}

func TestEmbeddingSkipsUnknownTokens(t *testing.T) {
	model, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	vectors, err := model.Embed(context.Background(), []string{"hello", "hello \u0800", "\u0800"})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(vectors[0], vectors[1]) {
		t.Fatal("unknown token changed the embedding")
	}
	for _, value := range vectors[2] {
		if value != 0 {
			t.Fatal("unknown-only input did not produce a zero vector")
		}
	}
}

func TestEmbeddingClipsInputLikeModel2Vec(t *testing.T) {
	model, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	vectors, err := model.Embed(context.Background(), []string{strings.Repeat(" ", 3584) + "hello"})
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range vectors[0] {
		if value != 0 {
			t.Fatal("text beyond Model2Vec's input character limit changed the embedding")
		}
	}
	unicodePrefix := strings.Repeat("中 ", 1792)
	vectors, err = model.Embed(context.Background(), []string{unicodePrefix, unicodePrefix + "hello"})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(vectors[0], vectors[1]) {
		t.Fatal("character clipping differs for Unicode input")
	}
}
