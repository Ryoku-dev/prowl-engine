package sourcefilter

import (
	"bytes"
	"strings"
	"testing"
)

func TestCanonicalPreservesCoordinates(t *testing.T) {
	input := []byte("\r\n<!-- prowl-agent -->\r\nSECRET one\r\n<!-- /prowl-agent -->\r\n## Human\r\n<!-- prowl-agent:map -->SECRET two<!-- /prowl-agent:map --> end\r\n")
	got := Canonical("nested/agents.md", input)
	if len(got) != len(input) {
		t.Fatalf("length changed: %d != %d", len(got), len(input))
	}
	for i := range input {
		if (input[i] == '\n' || input[i] == '\r') && got[i] != input[i] {
			t.Fatalf("newline changed at %d", i)
		}
	}
	if bytes.Contains(got, []byte("SECRET")) || !bytes.Contains(got, []byte("## Human")) || !bytes.Contains(got, []byte(" end")) {
		t.Fatalf("unexpected canonical contents %q", got)
	}
	if string(input) == string(got) || !strings.Contains(string(input), "SECRET one") {
		t.Fatal("source modified or block not filtered")
	}
}

func TestCanonicalUnclosedMarkerFailsOpenForIndexing(t *testing.T) {
	input := []byte("## Human\n<!-- prowl-agent -->\nkeep this content\n")
	if got := Canonical("AGENTS.md", input); !bytes.Equal(got, input) {
		t.Fatalf("unclosed block hid content: %q", got)
	}
}
