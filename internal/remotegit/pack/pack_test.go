package pack

import (
	"bytes"
	"compress/zlib"
	"context"
	"crypto/sha1"
	"encoding/binary"
	"errors"
	"testing"

	"github.com/neur0map/prowl/internal/remotegit/object"
)

func fixturePack(t *testing.T, typ int, data []byte, declared int) []byte {
	t.Helper()
	var b bytes.Buffer
	b.WriteString("PACK")
	_ = binary.Write(&b, binary.BigEndian, uint32(2))
	_ = binary.Write(&b, binary.BigEndian, uint32(1))
	size := declared
	first := byte(typ<<4) | byte(size&15)
	size >>= 4
	if size > 0 {
		first |= 128
	}
	b.WriteByte(first)
	for size > 0 {
		value := byte(size & 127)
		size >>= 7
		if size > 0 {
			value |= 128
		}
		b.WriteByte(value)
	}
	zw := zlib.NewWriter(&b)
	if _, err := zw.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	sum := sha1.Sum(b.Bytes())
	b.Write(sum[:])
	return b.Bytes()
}
func TestPackRejectsWithoutPublishing(t *testing.T) {
	valid := fixturePack(t, int(object.Blob), []byte("hello"), 5)
	checksum := bytes.Clone(valid)
	checksum[len(checksum)-1] ^= 1
	count := bytes.Clone(valid)
	binary.BigEndian.PutUint32(count[8:12], 100)
	for _, tc := range []struct {
		name    string
		data    []byte
		options Options
	}{
		{"checksum", checksum, Options{}},
		{"truncated", valid[:len(valid)-1], Options{}},
		{"trailing", append(bytes.Clone(valid), 1), Options{}},
		{"declared-short", fixturePack(t, 3, []byte("hello"), 4), Options{}},
		{"count", count, Options{MaxObjects: 2}},
		{"object-size", valid, Options{MaxObjectSize: 4}},
		{"workspace", valid, Options{MaxInflatedBytes: 9}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			published := 0
			err := Parse(bytes.NewReader(tc.data), tc.options, func(Raw) error { published++; return nil })
			if err == nil || published != 0 {
				t.Fatalf("err=%v published=%d", err, published)
			}
		})
	}
	var got Raw
	if err := Parse(bytes.NewReader(valid), Options{}, func(r Raw) error { got = r; return nil }); err != nil {
		t.Fatal(err)
	}
	if got.OID != object.Hash(object.Blob, []byte("hello")) || string(got.Data) != "hello" {
		t.Fatalf("wrong verified object: %#v", got)
	}
}
func TestPackCancellationAndInvocationBudget(t *testing.T) {
	data := fixturePack(t, 3, []byte("hello"), 5)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := Parse(bytes.NewReader(data), Options{Context: ctx}, func(Raw) error { t.Fatal("published canceled object"); return nil }); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	used := int64(6)
	if err := Parse(bytes.NewReader(data), Options{UsedBytes: &used, MaxInflatedBytes: 10}, func(Raw) error { t.Fatal("published over-budget object"); return nil }); !errors.Is(err, ErrLimit) {
		t.Fatal(err)
	}
}
func TestDeltaOverflowAndOutputLimit(t *testing.T) {
	overflow := append(bytes.Repeat([]byte{0xff}, 9), byte(0x7f))
	if _, n := varint(overflow); n != 0 {
		t.Fatal("accepted overflowing varint")
	}
	if _, err := ApplyDeltaLimited([]byte("a"), []byte{1, 100, 1, 'b'}, 8); !errors.Is(err, ErrLimit) {
		t.Fatal(err)
	}
	if _, err := ApplyDeltaLimited([]byte("a"), []byte{1, 1, 0x91, 2, 1}, 8); err == nil {
		t.Fatal("accepted out-of-range copy")
	}
}

func packEntry(t *testing.T, b *bytes.Buffer, typ int, prefix, data []byte) int {
	t.Helper()
	offset := b.Len()
	size := len(data)
	first := byte(typ<<4) | byte(size&15)
	size >>= 4
	if size > 0 {
		first |= 128
	}
	b.WriteByte(first)
	for size > 0 {
		value := byte(size & 127)
		size >>= 7
		if size > 0 {
			value |= 128
		}
		b.WriteByte(value)
	}
	b.Write(prefix)
	zw := zlib.NewWriter(b)
	if _, err := zw.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return offset
}
func TestForwardAndDuplicateDeltaBasesKeepTheirOffsets(t *testing.T) {
	var wire bytes.Buffer
	wire.WriteString("PACK")
	_ = binary.Write(&wire, binary.BigEndian, uint32(2))
	_ = binary.Write(&wire, binary.BigEndian, uint32(4))
	base := object.Hash(object.Blob, []byte("hello"))
	offset := packEntry(t, &wire, 7, base[:], []byte{5, 6, 0x90, 5, 1, '!'})
	packEntry(t, &wire, 3, nil, []byte("hello!"))
	packEntry(t, &wire, 3, nil, []byte("hello"))
	distance := wire.Len() - offset
	if distance > 127 {
		t.Fatal("fixture needs a multibyte distance")
	}
	packEntry(t, &wire, 6, []byte{byte(distance)}, []byte{6, 7, 0x90, 6, 1, '?'})
	sum := sha1.Sum(wire.Bytes())
	wire.Write(sum[:])
	got := map[object.OID]string{}
	if err := Parse(bytes.NewReader(wire.Bytes()), Options{}, func(raw Raw) error { got[raw.OID] = string(raw.Data); return nil }); err != nil {
		t.Fatal(err)
	}
	final := object.Hash(object.Blob, []byte("hello!?"))
	if got[final] != "hello!?" {
		t.Fatalf("lost duplicate base offset: %v", got)
	}
}

type failedTailReader struct {
	data []byte
	err  error
}

func (r *failedTailReader) Read(p []byte) (int, error) {
	if len(r.data) == 0 {
		return 0, r.err
	}
	n := copy(p, r.data)
	r.data = r.data[n:]
	return n, r.err
}

type noProgressReader struct{}

func (noProgressReader) Read([]byte) (int, error) { return 0, nil }
func TestPackNeverDropsAnInputErrorOrLoopsOnNoProgress(t *testing.T) {
	wire := fixturePack(t, 3, []byte("hello"), 5)
	failure := errors.New("fixture input failure")
	if err := Parse(&failedTailReader{data: wire, err: failure}, Options{}, func(Raw) error { t.Fatal("published after input failure"); return nil }); !errors.Is(err, failure) {
		t.Fatal(err)
	}
	if err := Parse(noProgressReader{}, Options{}, func(Raw) error { return nil }); err == nil {
		t.Fatal("accepted a non-progressing input")
	}
}
