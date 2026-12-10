package cppcommands

import (
	"context"
	"errors"
	"testing"
)

func TestConditionCacheReuseSeparationAndCancellation(t *testing.T) {
	source := CompactConditionSource([]byte("#if FEATURE\n#include <a.h>\n#else\n#include <b.h>\n#endif\n"))
	cache := NewConditionCache(1024)
	enabled := parseArguments(t.TempDir(), []string{"clang++", "-DFEATURE=1"})
	disabled := parseArguments(t.TempDir(), []string{"clang++", "-UFEATURE"})
	for _, tc := range []struct {
		line    int
		command Search
		want    int
	}{{2, enabled, 1}, {4, enabled, -1}, {2, disabled, -1}, {4, disabled, 1}} {
		got, err := cache.At(context.Background(), "main.cpp", source, tc.line, tc.command)
		if err != nil || got != tc.want {
			t.Fatalf("line %d got %d %v, want %d", tc.line, got, err, tc.want)
		}
	}
	if len(cache.entries) != 2 {
		t.Fatalf("got %d entries; want two configurations", len(cache.entries))
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := cache.At(ctx, "main.cpp", source, 2, enabled); !errors.Is(err, context.Canceled) {
		t.Fatalf("cache hit ignored cancellation: %v", err)
	}
	bounded := NewConditionCache(100)
	if _, err := bounded.At(context.Background(), "large.cpp", source, 2, enabled); err != nil {
		t.Fatal(err)
	}
	if bounded.used > bounded.maxBytes {
		t.Fatal("cache exceeded byte budget")
	}
}

func TestConditionCacheNewTraversalUsesNewSource(t *testing.T) {
	cmd := parseArguments(t.TempDir(), []string{"clang++", "-DFEATURE=1"})
	for _, tc := range []struct {
		source string
		want   int
	}{
		{"#if FEATURE\n#include <a.h>\n#endif\n", 1},
		{"#if 0\n#include <a.h>\n#endif\n", -1},
	} {
		cache := NewConditionCache(1024)
		got, err := cache.At(context.Background(), "main.cpp", CompactConditionSource([]byte(tc.source)), 2, cmd)
		if err != nil || got != tc.want {
			t.Fatalf("got %d %v, want %d", got, err, tc.want)
		}
	}
}
