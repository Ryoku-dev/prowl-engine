// Adapted from ExploreRepo, copyright (c) 2026 autowert66 (MIT). See NOTICE.md.
// Package pack parses git packfiles from a stream and resolves deltas.
package pack

import (
	"bytes"
	"compress/zlib"
	"context"
	"crypto/sha1"
	"errors"
	"fmt"
	"hash"
	"io"

	"github.com/neur0map/prowl/internal/remotegit/object"
)

// ErrLimit marks a pack rejected for exceeding a caller-imposed size limit, so
// a caller can tell a budget rejection from malformed data.
var ErrLimit = errors.New("pack: size limit exceeded")

// Raw is a fully resolved object.
type Raw struct {
	OID  object.OID
	Type object.Type
	Data []byte
}

type Options struct {
	// Base looks up a REF_DELTA base that is not in the pack (e.g. in the local store).
	Base func(object.OID) (object.Type, []byte, bool)
	// MaxObjectSize rejects objects whose declared size exceeds it (0 = 1 GiB).
	MaxObjectSize int64
	// MaxTotalBytes rejects a pack once the resolved object data retained so far
	// exceeds it (0 = unlimited). It bounds decompression bombs.
	MaxTotalBytes int64
	// Context is checked during input, inflation and delta resolution.
	Context    context.Context
	MaxObjects uint32
	// MaxInflatedBytes includes delta instructions, not only retained results.
	MaxInflatedBytes int64
	// UsedBytes is an optional invocation-wide decompression/workspace counter.
	UsedBytes *int64
}

const (
	typOfsDelta = 6
	typRefDelta = 7
)

// reader is a byte-at-a-time friendly buffered reader that tracks the stream
// offset and lazily SHA-1s consumed bytes (so the trailer can be excluded).
type reader struct {
	src        io.Reader
	buf        []byte
	pos        int
	end        int
	hashed     int
	base       int64
	h          hash.Hash
	pendingErr error
}

func newReader(src io.Reader) *reader {
	return &reader{src: src, buf: make([]byte, 64*1024), h: sha1.New()}
}

func (r *reader) flushHash() {
	r.h.Write(r.buf[r.hashed:r.pos])
	r.hashed = r.pos
}

func (r *reader) fill() error {
	if r.pendingErr != nil {
		return r.pendingErr
	}
	r.flushHash()
	r.base += int64(r.end)
	r.pos, r.end, r.hashed = 0, 0, 0
	for range 100 {
		n, err := r.src.Read(r.buf)
		if n > 0 {
			r.end = n
			r.pendingErr = err
			return nil
		}
		if err != nil {
			return err
		}
	}
	return io.ErrNoProgress
}

func (r *reader) ReadByte() (byte, error) {
	if r.pos == r.end {
		if err := r.fill(); err != nil {
			return 0, err
		}
	}
	b := r.buf[r.pos]
	r.pos++
	return b, nil
}

func (r *reader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if r.pos == r.end {
		if err := r.fill(); err != nil {
			return 0, err
		}
	}
	n := copy(p, r.buf[r.pos:r.end])
	r.pos += n
	return n, nil
}

func (r *reader) offset() int64 { return r.base + int64(r.pos) }

type stored struct {
	typ  object.Type
	data []byte
}

type pendingRef struct {
	off   int64
	delta []byte
}

// deltaLimit returns the largest result a delta may produce, bounded by the
// per-object cap and by what is left of the total pack budget.
func deltaLimit(maxObject, maxTotal, total int64) (uint64, error) {
	if maxObject <= 0 {
		maxObject = int64(MaxDeltaResult)
	}
	max := uint64(maxObject)
	if maxTotal > 0 {
		remaining := maxTotal - total
		if remaining <= 0 {
			return 0, fmt.Errorf("%w: object data exceeds %d-byte limit", ErrLimit, maxTotal)
		}
		if uint64(remaining) < max {
			max = uint64(remaining)
		}
	}
	return max, nil
}

// Parse publishes nothing until the complete pack, trailer and EOF are valid.
func Parse(src io.Reader, opt Options, sink func(Raw) error) error {
	if opt.Context == nil {
		opt.Context = context.Background()
	}
	if opt.MaxObjects == 0 {
		opt.MaxObjects = 100000
	}
	if opt.MaxTotalBytes <= 0 {
		opt.MaxTotalBytes = 128 << 20
	}
	if opt.MaxInflatedBytes <= 0 {
		opt.MaxInflatedBytes = opt.MaxTotalBytes
	}
	if opt.UsedBytes == nil {
		opt.UsedBytes = new(int64)
	}
	var staged []Raw
	err := parse(contextReader{opt.Context, src}, opt, func(raw Raw) error {
		staged = append(staged, raw)
		return opt.Context.Err()
	})
	if err != nil {
		return err
	}
	if err := opt.Context.Err(); err != nil {
		return err
	}
	for _, raw := range staged {
		if err := sink(raw); err != nil {
			return err
		}
	}
	return nil
}

type contextReader struct {
	ctx context.Context
	src io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.src.Read(p)
}

func parse(src io.Reader, opt Options, sink func(Raw) error) error {
	if opt.MaxObjectSize <= 0 {
		opt.MaxObjectSize = 1 << 30
	}
	r := newReader(src)
	var hdr [12]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return fmt.Errorf("pack: reading header: %w", noEOF(err))
	}
	if string(hdr[:4]) != "PACK" {
		return errors.New("pack: bad signature")
	}
	ver := be32(hdr[4:])
	if ver != 2 && ver != 3 {
		return fmt.Errorf("pack: unsupported version %d", ver)
	}
	count := be32(hdr[8:])

	byOffset := map[int64]stored{}
	if count > opt.MaxObjects {
		return fmt.Errorf("%w: object count", ErrLimit)
	}
	charge := func(n int64) error {
		if n > opt.MaxInflatedBytes-*opt.UsedBytes {
			return fmt.Errorf("%w: inflated bytes", ErrLimit)
		}
		*opt.UsedBytes += n
		return nil
	}
	byOID := map[object.OID]int64{}
	pending := map[object.OID][]pendingRef{} // keyed by base oid
	var zr io.ReadCloser

	// retain accounts for bytes the parser keeps, so a pack cannot exceed the
	// caller's memory budget through pending deltas as well as emitted objects.
	var total int64
	retain := func(n int) error {
		if err := charge(int64(n)); err != nil {
			return err
		}
		if opt.MaxTotalBytes <= 0 {
			return nil
		}
		total += int64(n)
		if total > opt.MaxTotalBytes {
			return fmt.Errorf("%w: object data exceeds %d-byte limit", ErrLimit, opt.MaxTotalBytes)
		}
		return nil
	}

	// applyDelta bounds the result by what is left of the budget, so a delta
	// cannot allocate past it and wait for retain to reject the result.
	applyDelta := func(base, delta []byte) ([]byte, error) {
		max, err := deltaLimit(opt.MaxObjectSize, opt.MaxTotalBytes, total)
		if err != nil {
			return nil, err
		}
		remaining := opt.MaxInflatedBytes - *opt.UsedBytes
		if remaining <= 0 {
			return nil, fmt.Errorf("%w: inflated bytes", ErrLimit)
		}
		if uint64(remaining) < max {
			max = uint64(remaining)
		}
		return ApplyDeltaLimited(base, delta, max)
	}

	emit := func(off int64, t object.Type, data []byte) error {
		if err := retain(len(data)); err != nil {
			return err
		}
		oid := object.Hash(t, data)
		byOffset[off] = stored{t, data}
		byOID[oid] = off
		if err := sink(Raw{oid, t, data}); err != nil {
			return err
		}
		// resolve any REF_DELTAs waiting for this object
		work := []object.OID{oid}
		for len(work) > 0 {
			base := work[0]
			work = work[1:]
			waiting := pending[base]
			if len(waiting) == 0 {
				continue
			}
			delete(pending, base)
			bo := byOID[base]
			bs := byOffset[bo]
			for _, p := range waiting {
				res, err := applyDelta(bs.data, p.delta)
				if err != nil {
					return err
				}
				if err := retain(len(res)); err != nil {
					return err
				}
				o := object.Hash(bs.typ, res)
				byOID[o] = p.off
				byOffset[p.off] = stored{bs.typ, res}
				if err := sink(Raw{o, bs.typ, res}); err != nil {
					return err
				}
				work = append(work, o)
			}
		}
		return nil
	}

	for i := range count {
		if err := opt.Context.Err(); err != nil {
			return err
		}
		off := r.offset()
		b, err := r.ReadByte()
		if err != nil {
			return fmt.Errorf("pack: object %d: %w", i, noEOF(err))
		}
		typ := int(b>>4) & 7
		size := uint64(b & 0x0f)
		shift := uint(4)
		for b&0x80 != 0 {
			if b, err = r.ReadByte(); err != nil {
				return fmt.Errorf("pack: object %d: %w", i, noEOF(err))
			}
			size |= uint64(b&0x7f) << shift
			shift += 7
			if shift > 63 {
				return errors.New("pack: object size overflow")
			}
		}
		if size > uint64(opt.MaxObjectSize) {
			return fmt.Errorf("%w: object of %d bytes", ErrLimit, size)
		}
		if opt.MaxTotalBytes > 0 && int64(size) > opt.MaxTotalBytes-total {
			return fmt.Errorf("%w: object data exceeds %d-byte limit", ErrLimit, opt.MaxTotalBytes)
		}
		if err := charge(int64(size)); err != nil {
			return err
		}
		var baseOff int64
		var baseOID object.OID
		switch typ {
		case typOfsDelta:
			c, err := r.ReadByte()
			if err != nil {
				return noEOF(err)
			}
			v := int64(c & 0x7f)
			for c&0x80 != 0 {
				if c, err = r.ReadByte(); err != nil {
					return noEOF(err)
				}
				if v > (int64(^uint64(0)>>1)>>7)-1 {
					return errors.New("pack: ofs-delta offset overflow")
				}
				v = ((v + 1) << 7) | int64(c&0x7f)
			}
			baseOff = off - v
			if v <= 0 || baseOff < 0 {
				return errors.New("pack: bad ofs-delta offset")
			}
		case typRefDelta:
			if _, err := io.ReadFull(r, baseOID[:]); err != nil {
				return noEOF(err)
			}
		case 1, 2, 3, 4:
		default:
			return fmt.Errorf("pack: unknown object type %d", typ)
		}

		// inflate exactly one zlib stream
		if zr == nil {
			zr, err = zlib.NewReader(r)
		} else {
			err = zr.(zlib.Resetter).Reset(r, nil)
		}
		if err != nil {
			return fmt.Errorf("pack: object %d: %w", i, err)
		}
		data := make([]byte, size)
		if _, err := io.ReadFull(zr, data); err != nil {
			return fmt.Errorf("pack: object %d: inflate: %w", i, noEOF(err))
		}
		var one [1]byte
		if n, err := zr.Read(one[:]); n != 0 || err != io.EOF {
			if err == nil || err == io.EOF {
				err = errors.New("object longer than declared size")
			}
			return fmt.Errorf("pack: object %d: %w", i, err)
		}

		switch typ {
		case 1, 2, 3, 4:
			if err := emit(off, object.Type(typ), data); err != nil {
				return err
			}
		case typOfsDelta:
			base, ok := byOffset[baseOff]
			if !ok {
				return errors.New("pack: ofs-delta base not found")
			}
			res, err := applyDelta(base.data, data)
			if err != nil {
				return fmt.Errorf("pack: %w", err)
			}
			if err := emit(off, base.typ, res); err != nil {
				return err
			}
		case typRefDelta:
			if bo, ok := byOID[baseOID]; ok {
				base := byOffset[bo]
				res, err := applyDelta(base.data, data)
				if err != nil {
					return fmt.Errorf("pack: %w", err)
				}
				if err := emit(off, base.typ, res); err != nil {
					return err
				}
			} else if opt.Base != nil {
				if t, bd, ok := opt.Base(baseOID); ok {
					res, err := applyDelta(bd, data)
					if err != nil {
						return fmt.Errorf("pack: %w", err)
					}
					if err := emit(off, t, res); err != nil {
						return err
					}
					continue
				}
				if err := retain(len(data)); err != nil {
					return err
				}
				pending[baseOID] = append(pending[baseOID], pendingRef{off, data})
			} else {
				if err := retain(len(data)); err != nil {
					return err
				}
				pending[baseOID] = append(pending[baseOID], pendingRef{off, data})
			}
		}
	}

	// unresolved REF_DELTAs may still have bases in the local store
	for base, list := range pending {
		if opt.Base == nil {
			return fmt.Errorf("pack: unresolved delta base %s", base)
		}
		t, bd, ok := opt.Base(base)
		if !ok {
			return fmt.Errorf("pack: unresolved delta base %s", base)
		}
		for _, p := range list {
			res, err := applyDelta(bd, p.delta)
			if err != nil {
				return fmt.Errorf("pack: %w", err)
			}
			if err := retain(len(res)); err != nil {
				return err
			}
			if err := sink(Raw{object.Hash(t, res), t, res}); err != nil {
				return err
			}
		}
	}

	// trailer
	r.flushHash()
	want := r.h.Sum(nil)
	var trailer [20]byte
	if _, err := io.ReadFull(r, trailer[:]); err != nil {
		return fmt.Errorf("pack: reading trailer: %w", noEOF(err))
	}
	if !bytes.Equal(trailer[:], want) {
		return errors.New("pack: checksum mismatch")
	}
	var extra [1]byte
	if n, err := r.Read(extra[:]); n != 0 || err != io.EOF {
		if err != nil && err != io.EOF {
			return err
		}
		return errors.New("pack: trailing data")
	}
	return nil
}

func be32(b []byte) uint32 {
	return uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
}

func noEOF(err error) error {
	if err == io.EOF {
		return io.ErrUnexpectedEOF
	}
	return err
}
