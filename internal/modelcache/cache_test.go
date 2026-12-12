package modelcache

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func byteCodec() Codec[[]byte] {
	return Codec[[]byte]{Clone: slices.Clone[[]byte], Size: func(v []byte) int64 { return int64(cap(v)) }, Encode: func(v []byte) ([]byte, error) { return v, nil }, Decode: func(v []byte) ([]byte, error) { return slices.Clone(v), nil }}
}
func TestCacheIdentityAndMutationIsolation(t *testing.T) {
	c := New(Config{}, byteCodec())
	ctx := context.Background()
	var calls int
	compute := func(context.Context) ([]byte, error) { calls++; return []byte{byte(calls)}, nil }
	base := NewKey("model-a@sha", "tokenizer-v1", "embed", "private input")
	got, err := c.Get(ctx, base, compute)
	if err != nil {
		t.Fatal(err)
	}
	got[0] = 99
	again, err := c.Get(ctx, base, compute)
	if err != nil || !reflect.DeepEqual(again, []byte{1}) {
		t.Fatalf("cached value mutated: %v, %v", again, err)
	}
	for _, key := range []Key{NewKey("model-b@sha", "tokenizer-v1", "embed", "private input"), NewKey("model-a@sha", "tokenizer-v2", "embed", "private input"), NewKey("model-a@sha", "tokenizer-v1", "tokens", "private input"), NewKey("model-a@sha", "tokenizer-v1", "embed", "other input")} {
		if _, err := c.Get(ctx, key, compute); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 5 {
		t.Fatalf("wrong-model/preprocessing/operation/input collision: %d calls", calls)
	}
	if NewKey("ab", "c", "", "") == NewKey("a", "bc", "", "") {
		t.Fatal("unframed identity collision")
	}
}

// Signals after a waiter has registered, without scheduler sleeps or polling.
type enteredContext struct {
	context.Context
	once    sync.Once
	entered chan struct{}
}

func (ctx *enteredContext) Done() <-chan struct{} {
	ctx.once.Do(func() { close(ctx.entered) })
	return ctx.Context.Done()
}

func TestCacheSingleFlightIndependentCancellation(t *testing.T) {
	c := New(Config{MaxFlights: 1}, byteCodec())
	key := NewKey("m", "p", "embed", "same")
	started, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	compute := func(ctx context.Context) ([]byte, error) {
		if calls.Add(1) == 1 {
			close(started)
		}
		select {
		case <-release:
			return []byte{7}, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	leader, cancel := context.WithCancel(context.Background())
	left := make(chan error, 1)
	go func() { _, err := c.Get(leader, key, compute); left <- err }()
	<-started
	follower := &enteredContext{Context: context.Background(), entered: make(chan struct{})}
	right := make(chan []byte, 1)
	go func() {
		v, err := c.Get(follower, key, compute)
		if err != nil {
			right <- nil
		} else {
			right <- v
		}
	}()
	<-follower.entered
	cancel()
	if err := <-left; !errors.Is(err, context.Canceled) {
		t.Fatalf("leader: %v", err)
	}
	close(release)
	if v := <-right; !reflect.DeepEqual(v, []byte{7}) || calls.Load() != 1 {
		t.Fatalf("follower lost shared work: %v, calls=%d", v, calls.Load())
	}
}

func TestCacheLastCancellationAndClearPreventReplay(t *testing.T) {
	for _, clearCache := range []bool{false, true} {
		c := New(Config{}, byteCodec())
		key := NewKey("m", "p", "embed", "x")
		started, stopped := make(chan struct{}), make(chan struct{})
		ctx, cancel := context.WithCancel(context.Background())
		result := make(chan error, 1)
		go func() {
			_, err := c.Get(ctx, key, func(work context.Context) ([]byte, error) {
				close(started)
				<-work.Done()
				close(stopped)
				return []byte("stale"), nil
			})
			result <- err
		}()
		<-started
		if clearCache {
			if err := c.Clear(); err != nil {
				t.Fatal(err)
			}
		} else {
			cancel()
		}
		<-stopped
		if err := <-result; !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled work published: %v", err)
		}
		cancel()
		v, err := c.Get(context.Background(), key, func(context.Context) ([]byte, error) { return []byte("fresh"), nil })
		if err != nil || string(v) != "fresh" {
			t.Fatalf("stale replay: %q %v", v, err)
		}
	}
}

func TestCacheLRUTTLAndByteAdmission(t *testing.T) {
	c := New(Config{MaxEntries: 2, MaxBytes: 202, TTL: time.Minute}, byteCodec())
	now := time.Unix(100, 0)
	c.now = func() time.Time { return now }
	var calls int
	get := func(input string) {
		t.Helper()
		_, err := c.Get(context.Background(), NewKey("m", "p", "embed", input), func(context.Context) ([]byte, error) {
			calls++
			// The cache accounts for capacity, including allocator rounding.
			value := make([]byte, len(input))
			copy(value, input)
			return value, nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	get("a")
	get("b")
	get("a")
	get("c")
	get("b")
	if calls != 4 {
		t.Fatalf("LRU did not evict b: %d", calls)
	}
	now = now.Add(time.Minute)
	get("b")
	if calls != 5 {
		t.Fatal("TTL was refreshed on hit")
	}
	get("01234567890123456789012345678901234567890123456789012345678901234567890123456789012345678901234567890123456789")
	if n, bytes := c.Stats(); n > 2 || bytes > 202 {
		t.Fatalf("unbounded cache: %d %d", n, bytes)
	}
}

func TestCachePolicyInvalidatesHitsAndCanceledHit(t *testing.T) {
	var allowed atomic.Bool
	allowed.Store(true)
	c := New(Config{Allowed: func(context.Context) bool { return allowed.Load() }}, byteCodec())
	key := NewKey("m", "p", "embed", "x")
	calls := 0
	compute := func(context.Context) ([]byte, error) { calls++; return []byte{byte(calls)}, nil }
	_, _ = c.Get(context.Background(), key, compute)
	allowed.Store(false)
	got, err := c.Get(context.Background(), key, compute)
	if err != nil || got[0] != 2 {
		t.Fatalf("disabled policy accessed retained value: %v %v", got, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.Get(ctx, key, compute); !errors.Is(err, context.Canceled) || calls != 2 {
		t.Fatalf("canceled hit computed: %v calls=%d", err, calls)
	}
}

func BenchmarkCacheHit(b *testing.B) {
	c := New(Config{}, byteCodec())
	key := NewKey("immutable-model", "preprocess-v1", "embed", "query")
	compute := func(context.Context) ([]byte, error) { return make([]byte, 1024), nil }
	_, _ = c.Get(context.Background(), key, compute)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if _, err := c.Get(context.Background(), key, compute); err != nil {
			b.Fatal(err)
		}
	}
}

func TestCacheByteLimitIndependentOfEntryLimit(t *testing.T) {
	c := New(Config{MaxEntries: 10, MaxBytes: 200}, byteCodec())
	calls := 0
	get := func(input string) {
		t.Helper()
		_, err := c.Get(context.Background(), NewKey("m", "p", "e", input), func(context.Context) ([]byte, error) { calls++; return make([]byte, 10), nil })
		if err != nil {
			t.Fatal(err)
		}
	}
	get("a")
	get("b")
	get("a")
	if calls != 3 {
		t.Fatalf("byte budget failed to evict: %d computations", calls)
	}
	if entries, bytes := c.Stats(); entries != 1 || bytes > 200 {
		t.Fatalf("byte budget exceeded: %d %d", entries, bytes)
	}
}

func TestCacheFlightAdmissionCanBeCanceledWithoutComputing(t *testing.T) {
	c := New(Config{MaxFlights: 1}, byteCodec())
	started, release := make(chan struct{}), make(chan struct{})
	first := make(chan error, 1)
	go func() {
		_, err := c.Get(context.Background(), NewKey("m", "p", "e", "a"), func(context.Context) ([]byte, error) { close(started); <-release; return []byte{1}, nil })
		first <- err
	}()
	<-started
	ctx, cancel := context.WithCancel(context.Background())
	waiter := &enteredContext{Context: ctx, entered: make(chan struct{})}
	second := make(chan error, 1)
	var calls atomic.Int32
	go func() {
		_, err := c.Get(waiter, NewKey("m", "p", "e", "b"), func(context.Context) ([]byte, error) { calls.Add(1); return []byte{2}, nil })
		second <- err
	}()
	<-waiter.entered
	cancel()
	if err := <-second; !errors.Is(err, context.Canceled) || calls.Load() != 0 {
		t.Fatalf("canceled queued work ran: %v %d", err, calls.Load())
	}
	close(release)
	if err := <-first; err != nil {
		t.Fatal(err)
	}
}

func TestCacheClearReleasesWaitersBeforeComputationReturns(t *testing.T) {
	c := New(Config{}, byteCodec())
	key := NewKey("m", "p", "e", "x")
	started, release := make(chan struct{}), make(chan struct{})
	result := make(chan error, 1)
	go func() {
		_, err := c.Get(context.Background(), key, func(context.Context) ([]byte, error) { close(started); <-release; return []byte("stale"), nil })
		result <- err
	}()
	<-started
	if err := c.Clear(); err != nil {
		close(release)
		t.Fatal(err)
	}
	err := <-result
	close(release)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cleared waiter saw stale completion: %v", err)
	}
	value, err := c.Get(context.Background(), key, func(context.Context) ([]byte, error) { return []byte("fresh"), nil })
	if err != nil || string(value) != "fresh" {
		t.Fatalf("clear was repopulated by old work: %q %v", value, err)
	}
}
