package index

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestCppIncludeCacheReuseAndInvalidation(t *testing.T) {
	cache := newCppIncludeCache(1024)
	calls := 0
	parse := func(src []byte) ([]cppInclude, error) {
		calls++
		return []cppInclude{{path: string(src)}}, nil
	}
	ctx := context.Background()
	for _, src := range []string{"one", "one", "two", "one"} {
		got, err := cache.get(ctx, []byte(src), parse)
		if err != nil || len(got) != 1 || got[0].path != src {
			t.Fatalf("%q: %+v %v", src, got, err)
		}
	}
	if calls != 2 {
		t.Fatalf("parsed %d times, want 2", calls)
	}
	ctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := cache.get(ctx, []byte("one"), parse); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled cache hit: %v", err)
	}
}

func TestCppIncludeCacheBoundAndErrors(t *testing.T) {
	cache := newCppIncludeCache(140)
	calls := 0
	parse := func(src []byte) ([]cppInclude, error) {
		calls++
		return []cppInclude{{path: string(src)}}, nil
	}
	for _, src := range []string{"first", "second", "first"} {
		if _, err := cache.get(context.Background(), []byte(src), parse); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 3 {
		t.Fatalf("expected eviction, parsed %d times", calls)
	}
	failing := func([]byte) ([]cppInclude, error) { calls++; return nil, errors.New("bad source") }
	for range 2 {
		if _, err := cache.get(context.Background(), []byte("bad"), failing); err == nil {
			t.Fatal("parse error was cached")
		}
	}
	if calls != 5 {
		t.Fatalf("failed parses: %d", calls)
	}
}

func TestCppIncludeCacheCancellationDuringParse(t *testing.T) {
	cache := newCppIncludeCache(1024)
	ctx, cancel := context.WithCancel(context.Background())
	calls := 0
	parse := func([]byte) ([]cppInclude, error) {
		calls++
		cancel()
		return []cppInclude{{path: "a.h"}}, nil
	}
	if _, err := cache.get(ctx, []byte("content"), parse); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
	if _, err := cache.get(context.Background(), []byte("content"), parse); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("canceled parse cached: %d calls", calls)
	}
}

func BenchmarkCppIncludeSnapshot(b *testing.B) {
	source := []byte("#include <vector>\n" + strings.Repeat("int compute(int value) { return value + 1; }\n", 200))
	b.Run("cold", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			cache := newCppIncludeCache(4 << 20)
			if _, err := cache.get(context.Background(), source, extractCppIncludes); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("warm", func(b *testing.B) {
		cache := newCppIncludeCache(4 << 20)
		if _, err := cache.get(context.Background(), source, extractCppIncludes); err != nil {
			b.Fatal(err)
		}
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if _, err := cache.get(context.Background(), source, extractCppIncludes); err != nil {
				b.Fatal(err)
			}
		}
	})
}
