package query

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestPeekReportsByteLimitAndDoesNotInventLaterLine(t *testing.T) {
	root := t.TempDir()
	data := strings.Repeat("a", maxPeekBytes) + "\nneedle\n"
	if err := os.WriteFile(filepath.Join(root, "large.txt"), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	first, err := PeekLines(root, "large.txt", 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	if !first.Truncated {
		t.Fatal("byte-limited partial line reported as complete")
	}
	if _, err := PeekLines(root, "large.txt", 2, 2); err == nil {
		t.Fatal("unseen second line was silently clamped to the first")
	}
}

func TestPeekByteLimitDoesNotFlagCompleteRequestedPrefix(t *testing.T) {
	root := t.TempDir()
	data := "first\n" + strings.Repeat("a", maxPeekBytes)
	if err := os.WriteFile(filepath.Join(root, "large.txt"), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	first, err := PeekLines(root, "large.txt", 1, 1)
	if err != nil || first.Truncated || first.Text != "first" {
		t.Fatalf("complete prefix = %+v, %v", first, err)
	}
}

func TestPeekMarksPartialLineWhenEndPrecedesStart(t *testing.T) {
	root := t.TempDir()
	data := "first\n" + strings.Repeat("a", maxPeekBytes)
	if err := os.WriteFile(filepath.Join(root, "large.txt"), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	result, err := PeekLines(root, "large.txt", 2, 1)
	if err != nil || !result.Truncated || result.StartLine != 2 || result.EndLine != 2 {
		t.Fatalf("partial normalized range = %d-%d truncated=%t, %v", result.StartLine, result.EndLine, result.Truncated, err)
	}
}

func TestPeekDoesNotSplitUTF8AtByteLimit(t *testing.T) {
	root := t.TempDir()
	data := strings.Repeat("a", maxPeekBytes-1) + "é\n"
	if err := os.WriteFile(filepath.Join(root, "large.txt"), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	result, err := PeekLines(root, "large.txt", 1, 1)
	if err != nil || !result.Truncated || !utf8.ValidString(result.Text) {
		t.Fatalf("partial line has invalid UTF-8 or no truncation: valid=%t truncated=%t err=%v", utf8.ValidString(result.Text), result.Truncated, err)
	}
}
