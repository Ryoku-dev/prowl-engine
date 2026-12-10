//go:build linux

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReviewCleanupStaysInNamespaceAndRespectsActiveRequests(t *testing.T) {
	temp, outside := t.TempDir(), t.TempDir()
	t.Setenv("TMPDIR", temp)
	key, other := strings.Repeat("a", 64), strings.Repeat("b", 64)
	root, _, closeState, err := openEphemeralReviewState(key)
	if err != nil {
		t.Fatal(err)
	}
	if err := root.MkdirAll("reviews/plan", 0700); err != nil {
		t.Fatal(err)
	}
	if err := clearEphemeralReviewState(key); err == nil {
		t.Fatal("cleanup raced active request")
	}
	closeState()
	sibling := filepath.Join(temp, "hyakki-review-"+other)
	if err := os.Mkdir(sibling, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sibling, "keep"), []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "keep"), []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	namespace := filepath.Join(temp, "hyakki-review-"+key)
	if err := os.Symlink(outside, filepath.Join(namespace, "snapshots")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(namespace, "unrelated"), []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := clearEphemeralReviewState(key); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{filepath.Join(outside, "keep"), filepath.Join(sibling, "keep"), filepath.Join(namespace, "unrelated")} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("unrelated file %s: %v", path, err)
		}
	}
	if _, err := os.Lstat(filepath.Join(namespace, "reviews")); !os.IsNotExist(err) {
		t.Fatalf("review state remains: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(namespace, "snapshots")); !os.IsNotExist(err) {
		t.Fatalf("symlink remains: %v", err)
	}
	if err := clearEphemeralReviewState(key); err != nil {
		t.Fatal(err)
	}
	if err := clearEphemeralReviewState("../invalid"); err == nil {
		t.Fatal("invalid namespace accepted")
	}
}
