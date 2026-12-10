package boundedio

import (
	"encoding/binary"
	"fmt"
	"os"
	"unicode/utf16"
)

// decodeReparseTarget validates the kernel-provided lengths before decoding
// the UTF-16 path, including the length declared by the reparse header itself.
func decodeReparseTarget(buf []byte) (string, error) {
	invalid := func() (string, error) { return "", fmt.Errorf("%w: malformed reparse buffer", os.ErrInvalid) }
	if len(buf) < 8 {
		return invalid()
	}
	end := 8 + int(binary.LittleEndian.Uint16(buf[4:6]))
	if end > len(buf) {
		return invalid()
	}
	buf = buf[:end]
	const symlinkTag = 0xa000000c
	const mountPointTag = 0xa0000003
	var pathStart int
	switch binary.LittleEndian.Uint32(buf[:4]) {
	case symlinkTag:
		pathStart = 20
	case mountPointTag:
		pathStart = 16
	default:
		return "", fmt.Errorf("%w: not a symbolic link", os.ErrInvalid)
	}
	if len(buf) < pathStart {
		return invalid()
	}
	substOff, substLen := int(binary.LittleEndian.Uint16(buf[8:10])), int(binary.LittleEndian.Uint16(buf[10:12]))
	printOff, printLen := int(binary.LittleEndian.Uint16(buf[12:14])), int(binary.LittleEndian.Uint16(buf[14:16]))
	off, size := printOff, printLen
	if size == 0 {
		off, size = substOff, substLen
	}
	if off%2 != 0 || size%2 != 0 || off > len(buf)-pathStart || size > len(buf)-pathStart-off {
		return invalid()
	}
	data := buf[pathStart+off : pathStart+off+size]
	words := make([]uint16, len(data)/2)
	for i := range words {
		words[i] = binary.LittleEndian.Uint16(data[2*i:])
	}
	for i, word := range words {
		if word == 0 {
			words = words[:i]
			break
		}
	}
	return string(utf16.Decode(words)), nil
}
