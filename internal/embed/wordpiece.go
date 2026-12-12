package embed

import (
	"context"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/neur0map/prowl/internal/embed/unicode9"
)

// tokenizeIDs turns text into vocabulary IDs using the same recipe HuggingFace's
// WordPiece tokenizer applies for the bert-base-uncased / bge family the potion
// model was distilled from: BertNormalizer (clean, CJK spacing, strip accents,
// lowercase) -> BertPreTokenizer (split on whitespace and punctuation) ->
// greedy WordPiece with a "##" continuation prefix. No special tokens are added,
// matching model2vec's add_special_tokens=False. Any word with no matching
// subword becomes the unknown token.
func (m *Model) tokenizeIDs(text string) []int {
	ids, _ := m.tokenizeIDsContext(context.Background(), text)
	return ids
}

func (m *Model) tokenizeIDsContext(ctx context.Context, text string) ([]int, error) {
	if m.tokens == nil {
		return m.tokenizeUncached(ctx, text)
	}
	key := m.cacheKey("tokens", text)
	return m.tokens.Get(ctx, key, func(work context.Context) ([]int, error) {
		return m.tokenizeUncached(work, text)
	})
}

func (m *Model) tokenizeUncached(ctx context.Context, text string) ([]int, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var ids []int
	full := func() bool { return m.maxTokens > 0 && len(ids) >= m.maxTokens }
	appendWords := func(s string) error {
		words, err := preTokenizeContext(ctx, s)
		if err != nil {
			return err
		}
		for i, word := range words {
			if i%128 == 0 {
				if err := ctx.Err(); err != nil {
					return err
				}
			}
			m.wordpiece(word, &ids)
			if full() {
				ids = ids[:m.maxTokens]
				break
			}
		}
		return nil
	}
	appendNormalized := func(s string) error {
		normalized, err := normalizeTextContext(ctx, s)
		if err != nil {
			return err
		}
		padID, hasPad := m.vocab["[PAD]"]
		for hasPad && !full() {
			pos := strings.Index(normalized, "[pad]")
			if pos < 0 {
				break
			}
			end := pos + len("[pad]")
			before, _ := utf8.DecodeLastRuneInString(normalized[:pos])
			after, _ := utf8.DecodeRuneInString(normalized[end:])
			if (pos > 0 && isWordRune(before)) || (end < len(normalized) && isWordRune(after)) {
				if err := appendWords(normalized[:end]); err != nil {
					return err
				}
			} else {
				if err := appendWords(normalized[:pos]); err != nil {
					return err
				}
				if !full() {
					ids = append(ids, padID)
				}
			}
			normalized = normalized[end:]
		}
		if !full() {
			return appendWords(normalized)
		}
		return nil
	}
	for !full() {
		pos := strings.Index(text, "[UNK]")
		if pos < 0 {
			if err := appendNormalized(text); err != nil {
				return nil, err
			}
			break
		}
		if err := appendNormalized(text[:pos]); err != nil {
			return nil, err
		}
		if !full() {
			ids = append(ids, m.unkID)
		}
		text = text[pos+len("[UNK]"):]
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return ids, nil
}

func isWordRune(r rune) bool {
	return r == '_' || unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.IsMark(r)
}

// normalizeText applies BertNormalizer: control/whitespace cleanup, spaces
// around CJK characters, accent stripping (NFD, drop combining marks), and
// lowercasing.
func normalizeText(s string) string {
	result, _ := normalizeTextContext(context.Background(), s)
	return result
}

func normalizeTextContext(ctx context.Context, s string) (string, error) {
	var b strings.Builder
	b.Grow(len(s))
	count := 0
	for _, r := range s {
		if count%4096 == 0 {
			if err := ctx.Err(); err != nil {
				return "", err
			}
		}
		count++
		switch {
		case r == '\t' || r == '\n' || r == '\r':
			b.WriteByte(' ')
		case r == 0 || r == 0xFFFD || isControl(r):
			// dropped
		case isWhitespace(r):
			b.WriteByte(' ')
		case isCJK(r):
			b.WriteByte(' ')
			b.WriteRune(r)
			b.WriteByte(' ')
		default:
			b.WriteRune(r)
		}
	}
	// strip_accents (defaults to lowercase=true here) then lowercase.
	var out strings.Builder
	out.Grow(b.Len())
	var iter norm.Iter
	iter.InitString(norm.NFD, b.String())
	count = 0
	for !iter.Done() {
		if count%1024 == 0 {
			if err := ctx.Err(); err != nil {
				return "", err
			}
		}
		count++
		for _, r := range string(iter.Next()) {
			if unicode.Is(bertNonspacingMark, r) {
				continue
			}
			out.WriteRune(unicode.ToLower(r))
		}
	}
	return out.String(), ctx.Err()
}

// preTokenize splits normalized text on whitespace and emits each punctuation
// character as its own token (BertPreTokenizer).
func preTokenize(s string) []string {
	result, _ := preTokenizeContext(context.Background(), s)
	return result
}

func preTokenizeContext(ctx context.Context, s string) ([]string, error) {
	var out []string
	var cur strings.Builder
	flush := func() {
		if cur.Len() > 0 {
			out = append(out, cur.String())
			cur.Reset()
		}
	}
	count := 0
	for _, r := range s {
		if count%4096 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		count++
		switch {
		case r == ' ' || isWhitespace(r):
			flush()
		case isPunct(r):
			flush()
			out = append(out, string(r))
		default:
			cur.WriteRune(r)
		}
	}
	flush()
	return out, ctx.Err()
}

// wordpiece appends the greedy longest-match subword IDs for one word, or the
// unknown-token ID if the word is too long or cannot be fully segmented.
func (m *Model) wordpiece(word string, ids *[]int) {
	count := 0
	for range word {
		count++
		if count > m.maxChars {
			*ids = append(*ids, m.unkID)
			return
		}
	}
	if count == 0 {
		return
	}
	runes := []rune(word)
	pieces := make([]int, 0, 4)
	for start := 0; start < len(runes); {
		end := len(runes)
		id := -1
		for end > start {
			sub := string(runes[start:end])
			if start > 0 {
				sub = "##" + sub
			}
			if v, ok := m.vocab[sub]; ok {
				id = v
				break
			}
			end--
		}
		if id < 0 {
			// A word is unknown as a whole if any segment fails to match.
			*ids = append(*ids, m.unkID)
			return
		}
		pieces = append(pieces, id)
		start = end
	}
	*ids = append(*ids, pieces...)
}

// isControl reports whether r is a Unicode control character (category C*),
// excluding the tab/newline/carriage-return already handled as whitespace.
func isControl(r rune) bool {
	if r == '\t' || r == '\n' || r == '\r' {
		return false
	}
	return unicode.Is(bertOther, r)
}

// isWhitespace reports whether r is a space separator (BERT treats these, plus
// tab/newline/CR, as whitespace).
func isWhitespace(r rune) bool {
	return unicode.IsSpace(r)
}

// isPunct matches BERT's punctuation test: the ASCII punctuation ranges plus any
// Unicode punctuation category.
func isPunct(r rune) bool {
	if (r >= 33 && r <= 47) || (r >= 58 && r <= 64) || (r >= 91 && r <= 96) || (r >= 123 && r <= 126) {
		return true
	}
	return unicode.Is(bertPunctuation, r)
}

// isCJK reports whether r is in a CJK block that BERT space-pads for per-
// character tokenization.
func isCJK(r rune) bool {
	switch {
	case r >= 0x4E00 && r <= 0x9FFF,
		r >= 0x3400 && r <= 0x4DBF,
		r >= 0x20000 && r <= 0x2A6DF,
		r >= 0x2A700 && r <= 0x2B73F,
		r >= 0x2B740 && r <= 0x2B81F,
		r >= 0x2B920 && r <= 0x2CEAF,
		r >= 0xF900 && r <= 0xFAFF,
		r >= 0x2F800 && r <= 0x2FA1F:
		return true
	}
	return false
}
