package embed

import (
	"context"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestEmbeddingWindowsCoverLongInputs(t *testing.T) {
	m, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, source := range []string{strings.Repeat("hello ", 512) + "world", strings.Repeat("代码界 ", 600) + "tail", strings.Repeat("foo+bar;", 600)} {
		windows, err := m.EmbeddingWindows(context.Background(), source)
		if err != nil {
			t.Fatal(err)
		}
		if len(windows) < 2 {
			t.Fatalf("missing windows for %d bytes", len(source))
		}
		cursor := 0
		for _, w := range windows {
			if w.Start != cursor || w.End <= w.Start || w.End > len(source) || !utf8.ValidString(source[w.Start:w.End]) {
				t.Fatalf("bad window %+v at %d", w, cursor)
			}
			probe := *m
			probe.maxTokens++
			ids, err := probe.tokenizeIDsContext(context.Background(), source[w.Start:w.End])
			if err != nil || len(ids) > m.maxTokens {
				t.Fatalf("window truncates: %d tokens, err=%v", len(ids), err)
			}
			cursor = w.End
		}
		if cursor != len(source) {
			t.Fatalf("lost suffix at %d of %d", cursor, len(source))
		}
	}
}
