package pktline

import (
	"bytes"
	"io"
	"testing"
)

func TestRejectsMalformedAndOversizePackets(t *testing.T) {
	for _, wire := range [][]byte{[]byte("0003"), []byte("zzzz"), []byte("0008abc"), append([]byte("fff4"), bytes.Repeat([]byte{'x'}, 65520)...)} {
		if _, _, err := NewReader(bytes.NewReader(wire)).ReadPkt(); err == nil {
			t.Fatalf("accepted malformed packet with prefix %.4q", wire)
		}
	}
	if _, _, err := NewReader(bytes.NewReader(nil)).ReadPkt(); err != io.EOF {
		t.Fatal(err)
	}
}
func TestPacketControlBoundaries(t *testing.T) {
	reader := NewReader(bytes.NewBufferString("0000000100020005x"))
	for _, want := range []Kind{Flush, Delim, ResponseEnd, Data} {
		kind, p, err := reader.ReadPkt()
		if err != nil || kind != want {
			t.Fatalf("kind %v want %v: %v", kind, want, err)
		}
		if kind == Data && string(p) != "x" {
			t.Fatal(string(p))
		}
	}
}
