// Package modelcache caches derived static-model results, never source text.
package modelcache

import (
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"sync"
	"time"
)

// Key binds a result to immutable model, preprocessing and operation identities.
// Input is hashed immediately; no input string is retained in the key.
type Key [32]byte

func NewKey(model, preprocess, operation, input string) Key {
	h := sha256.New()
	var size [8]byte
	for _, s := range []string{model, preprocess, operation} {
		binary.LittleEndian.PutUint64(size[:], uint64(len(s)))
		h.Write(size[:])
		h.Write([]byte(s))
	}
	// Sum256 consumes the string conversion synchronously, avoiding a retained
	// or heap-copied plaintext input buffer in the streaming hash interface.
	inputHash := sha256.Sum256([]byte(input))
	h.Write(inputHash[:])
	var key Key
	h.Sum(key[:0])
	return key
}

// Config bounds retained results and concurrent computations. Zero values select
// small in-memory defaults. Allowed is checked on every access, including hits;
// callers with mutable privacy policy must supply it. Disk is always opt-in.
type Config struct {
	MaxEntries int
	MaxBytes   int64
	MaxFlights int
	TTL        time.Duration
	Allowed    func(context.Context) bool
	Disk       *Disk
}

// Codec defines ownership and retained size. Clone must return an independent
// value; Size includes all backing storage. Encode/Decode are needed only for Disk.
type Codec[T any] struct {
	Clone  func(T) T
	Size   func(T) int64
	Encode func(T) ([]byte, error)
	Decode func([]byte) (T, error)
}

type entry[T any] struct {
	key     Key
	value   T
	bytes   int64
	expires time.Time
}
type flight[T any] struct {
	done    chan struct{}
	cancel  context.CancelFunc
	waiters int
	value   T
	err     error
	closed  bool
}

type Cache[T any] struct {
	mu         sync.Mutex
	diskMu     sync.Mutex
	config     Config
	codec      Codec[T]
	entries    map[Key]*list.Element
	lru        list.List
	bytes      int64
	nextExpiry time.Time
	flights    map[Key]*flight[T]
	slots      chan struct{}
	now        func() time.Time
}

func New[T any](config Config, codec Codec[T]) *Cache[T] {
	if config.MaxEntries <= 0 {
		config.MaxEntries = 512
	}
	if config.MaxBytes <= 0 {
		config.MaxBytes = 4 << 20
	}
	if config.MaxFlights <= 0 {
		config.MaxFlights = 8
	}
	if config.TTL <= 0 {
		config.TTL = 5 * time.Minute
	}
	if codec.Clone == nil || codec.Size == nil {
		panic("modelcache: clone and size are required")
	}
	if config.Disk != nil && (codec.Encode == nil || codec.Decode == nil) {
		panic("modelcache: disk codec is required")
	}
	return &Cache[T]{config: config, codec: codec, entries: make(map[Key]*list.Element), flights: make(map[Key]*flight[T]), slots: make(chan struct{}, config.MaxFlights), now: time.Now}
}

func (c *Cache[T]) allowed(ctx context.Context) bool {
	return (c.config.Allowed == nil || c.config.Allowed(ctx)) &&
		(c.config.Disk == nil || c.config.Disk.options.Allowed(ctx))
}

// Get coalesces equal misses. Canceling one waiter does not cancel others; the
// last departing waiter cancels computation. Errors/canceled work are not cached.
// Compute transfers ownership of its result to the cache; callers own returned clones.
func (c *Cache[T]) Get(ctx context.Context, key Key, compute func(context.Context) (T, error)) (T, error) {
	var zero T
	for {
		if err := ctx.Err(); err != nil {
			return zero, err
		}
		if !c.allowed(ctx) {
			return compute(ctx)
		}
		c.mu.Lock()
		if element := c.entries[key]; element != nil {
			e := element.Value.(*entry[T])
			if c.now().Before(e.expires) {
				c.lru.MoveToFront(element)
				value := c.codec.Clone(e.value)
				c.mu.Unlock()
				if err := ctx.Err(); err != nil {
					return zero, err
				}
				if !c.allowed(ctx) {
					return compute(ctx)
				}
				return value, nil
			}
			c.remove(element)
		}
		if f := c.flights[key]; f != nil {
			f.waiters++
			c.mu.Unlock()
			return c.wait(ctx, key, f, compute)
		}
		// Do not build an unbounded queue of goroutines or retained inputs.
		select {
		case c.slots <- struct{}{}:
			work, cancel := context.WithCancel(context.WithoutCancel(ctx))
			f := &flight[T]{done: make(chan struct{}), cancel: cancel, waiters: 1}
			c.flights[key] = f
			c.mu.Unlock()
			go c.run(work, key, f, compute)
			return c.wait(ctx, key, f, compute)
		default:
			c.mu.Unlock()
		}
		// Wait without retaining an entry in the flight map, then retry lookup.
		select {
		case c.slots <- struct{}{}:
			<-c.slots
		case <-ctx.Done():
			return zero, ctx.Err()
		}
	}
}

func (c *Cache[T]) wait(ctx context.Context, key Key, f *flight[T], compute func(context.Context) (T, error)) (T, error) {
	var zero T
	select {
	case <-ctx.Done():
		c.mu.Lock()
		f.waiters--
		if f.waiters == 0 {
			f.cancel()
			if c.flights[key] == f {
				delete(c.flights, key)
			}
		}
		c.mu.Unlock()
		return zero, ctx.Err()
	case <-f.done:
		if err := ctx.Err(); err != nil {
			return zero, err
		}
		if f.err != nil {
			return zero, f.err
		}
		if !c.allowed(ctx) {
			return compute(ctx)
		}
		return c.codec.Clone(f.value), nil
	}
}

func (c *Cache[T]) run(ctx context.Context, key Key, f *flight[T], compute func(context.Context) (T, error)) {
	defer func() { f.cancel(); <-c.slots }()
	var value T
	var err error
	found := false
	expires := c.now().Add(c.config.TTL)
	if disk := c.config.Disk; disk != nil && c.allowed(ctx) {
		if raw, diskExpiry, ok := disk.read(ctx, key); ok {
			value, err = c.codec.Decode(raw)
			found = err == nil
			if diskExpiry.Before(expires) {
				expires = diskExpiry
			}
		}
	}
	if !found {
		err = ctx.Err()
		if err == nil {
			value, err = compute(ctx)
		}
	}
	if err == nil {
		err = ctx.Err()
	}
	if err == nil && !found && c.config.Disk != nil && c.allowed(ctx) {
		// Serialize persistence with Clear, never with memory hits/cancellation.
		c.diskMu.Lock()
		c.mu.Lock()
		active := c.flights[key] == f
		c.mu.Unlock()
		if active && ctx.Err() == nil && c.allowed(ctx) {
			if raw, encodeErr := c.codec.Encode(value); encodeErr == nil && c.allowed(ctx) {
				c.config.Disk.write(ctx, key, raw)
			}
		}
		c.diskMu.Unlock()
	}
	allowed := c.allowed(ctx)
	c.mu.Lock()
	defer c.mu.Unlock()
	if f.closed {
		return
	}
	if err == nil {
		err = ctx.Err()
	}
	if c.flights[key] == f {
		delete(c.flights, key)
		if err == nil && allowed {
			c.put(key, value, expires)
		}
	}
	f.value, f.err = value, err
	f.closed = true
	close(f.done)
}

func (c *Cache[T]) put(key Key, value T, expires time.Time) {
	bytes := c.codec.Size(value) + 96 // key, timestamps and LRU/map bookkeeping
	now := c.now()
	if bytes > c.config.MaxBytes || bytes < 96 || !now.Before(expires) {
		return
	}
	if old := c.entries[key]; old != nil {
		c.remove(old)
	}
	if !c.nextExpiry.IsZero() && !now.Before(c.nextExpiry) {
		c.nextExpiry = time.Time{}
		for _, element := range c.entries {
			e := element.Value.(*entry[T])
			if !now.Before(e.expires) {
				c.remove(element)
				continue
			}
			if c.nextExpiry.IsZero() || e.expires.Before(c.nextExpiry) {
				c.nextExpiry = e.expires
			}
		}
	}
	for len(c.entries) >= c.config.MaxEntries || c.bytes+bytes > c.config.MaxBytes {
		c.remove(c.lru.Back())
	}
	c.entries[key] = c.lru.PushFront(&entry[T]{key: key, value: value, bytes: bytes, expires: expires})
	c.bytes += bytes
	if c.nextExpiry.IsZero() || expires.Before(c.nextExpiry) {
		c.nextExpiry = expires
	}
}
func (c *Cache[T]) remove(element *list.Element) {
	e := element.Value.(*entry[T])
	delete(c.entries, e.key)
	c.bytes -= e.bytes
	c.lru.Remove(element)
}

// Clear invalidates retained and in-flight results. Existing waiters receive
// cancellation; computations finishing after Clear cannot repopulate the cache.
func (c *Cache[T]) Clear() error {
	c.mu.Lock()
	for key, f := range c.flights {
		f.cancel()
		f.err = context.Canceled
		f.closed = true
		delete(c.flights, key)
		close(f.done)
	}
	clear(c.entries)
	c.lru.Init()
	c.bytes = 0
	c.nextExpiry = time.Time{}
	c.mu.Unlock()
	if c.config.Disk != nil {
		c.diskMu.Lock()
		defer c.diskMu.Unlock()
		return c.config.Disk.Clear()
	}
	return nil
}

// Stats reports retained memory only, not caller-owned results or running work.
func (c *Cache[T]) Stats() (entries int, bytes int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries), c.bytes
}

var ErrDiskPolicy = errors.New("modelcache: disk caching requires an explicit private scope and policy")
