package boundedio

import (
	"encoding/binary"
	"errors"
	"os"
	"testing"
)

func TestDecodeReparseTargetBounds(t *testing.T) {
	valid := make([]byte, 24)
	binary.LittleEndian.PutUint32(valid, 0xa000000c)
	binary.LittleEndian.PutUint16(valid[4:], 16)
	binary.LittleEndian.PutUint16(valid[14:], 4)
	copy(valid[20:], []byte{'o', 0, 'k', 0})
	if got, err := decodeReparseTarget(valid); err != nil || got != "ok" {
		t.Fatalf("valid: %q %v", got, err)
	}
	mount := make([]byte, 20)
	binary.LittleEndian.PutUint32(mount, 0xa0000003)
	binary.LittleEndian.PutUint16(mount[4:], 12)
	binary.LittleEndian.PutUint16(mount[10:], 4)
	copy(mount[16:], []byte{'o', 0, 'k', 0})
	if got, err := decodeReparseTarget(mount); err != nil || got != "ok" {
		t.Fatalf("mount substitute: %q %v", got, err)
	}
	cases := [][]byte{nil, valid[:10], append([]byte(nil), valid...)}
	binary.LittleEndian.PutUint16(cases[2][12:], 0xfffe)
	odd := append([]byte(nil), valid...)
	binary.LittleEndian.PutUint16(odd[14:], 3)
	cases = append(cases, odd)
	short := append([]byte(nil), valid...)
	binary.LittleEndian.PutUint16(short[4:], 12)
	cases = append(cases, short)
	for i, data := range cases {
		if _, err := decodeReparseTarget(data); !errors.Is(err, os.ErrInvalid) {
			t.Errorf("case %d: %v", i, err)
		}
	}
}
