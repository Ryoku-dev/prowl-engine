package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neur0map/prowl/internal/embed"
	"github.com/neur0map/prowl/internal/index"
)

func TestWorkerSemanticRefreshAndInterruptedRecovery(t *testing.T) {
	ctx := context.Background()
	root, state := t.TempDir(), t.TempDir()
	write := func(name, contents string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("first.go", "package sample\nfunc OldBeacon() string { return \"old beacon\" }\n")
	write("second.go", "package sample\nfunc OtherBeacon() string { return \"other beacon\" }\n")
	w := newWorker()
	defer func() { w.close() }()
	query := func(operation, text string) response {
		t.Helper()
		res, err := w.query(ctx, request{Root: root, State: state, Operation: operation, Query: text})
		if err != nil {
			t.Fatalf("%s: %v", operation, err)
		}
		return res
	}
	status := func() {
		t.Helper()
		res := query("status", "")
		var data struct {
			Semantic struct {
				Chunks, Embedded, Remaining int
				Complete                    bool
			}
		}
		if err := json.Unmarshal(res.Result, &data); err != nil {
			t.Fatal(err)
		}
		if !data.Semantic.Complete || data.Semantic.Remaining != 0 || data.Semantic.Chunks == 0 || data.Semantic.Embedded != data.Semantic.Chunks {
			t.Fatalf("incomplete semantic coverage: %s", res.Result)
		}
	}
	status()
	project := w.projects[root+"\x00"+state]
	// Simulate interruption after the final vector was persisted, before the
	// completion marker was written.
	if err := project.Store.SetMeta("vectors_complete", "0"); err != nil {
		t.Fatal(err)
	}
	status()

	// Simulate a process stopping partway through a fresh embedding pass, then
	// reopen the same managed index in a new worker.
	if err := project.Store.ResetVectors(); err != nil {
		t.Fatal(err)
	}
	model, err := embed.Load()
	if err != nil {
		t.Fatal(err)
	}
	pass, err := index.BuildVectors(ctx, project.Store, model, embed.ModelName, index.VectorBudget{MaxChunks: 1}, nil)
	if err != nil || pass.Embedded != 1 || pass.Remaining < 1 {
		t.Fatalf("partial pass = %+v, %v", pass, err)
	}
	w.close()
	w = newWorker()
	status()

	write("first.go", "package sample\nfunc NewLighthouse() string { return \"new lighthouse\" }\n")
	if err := os.Remove(filepath.Join(root, "second.go")); err != nil {
		t.Fatal(err)
	}
	status()
	res := query("search", "NewLighthouse")
	if !strings.Contains(string(res.Result), "NewLighthouse") || strings.Contains(string(res.Result), "OldBeacon") || strings.Contains(string(res.Result), "OtherBeacon") {
		t.Fatalf("stale search after edit and deletion: %s", res.Result)
	}
}

func TestWorkerIndexesSemanticSuffixWindows(t *testing.T) {
	ctx := context.Background()
	root, state := t.TempDir(), t.TempDir()
	file := filepath.Join(root, "long.go")
	if err := os.WriteFile(file, []byte("package sample\n// "+strings.Repeat("hello ", 512)+"\n// world\n"), 0600); err != nil {
		t.Fatal(err)
	}
	w := newWorker()
	defer func() { w.close() }()
	if _, err := w.query(ctx, request{Root: root, State: state, Operation: "status"}); err != nil {
		t.Fatal(err)
	}
	model, err := embed.Load()
	if err != nil {
		t.Fatal(err)
	}
	vec, err := model.Embed(ctx, []string{"// world"})
	if err != nil {
		t.Fatal(err)
	}
	verify := func() {
		t.Helper()
		hits, err := w.projects[root+"\x00"+state].Store.VectorSearch(vec[0], 1)
		if err != nil || len(hits) != 1 || !strings.Contains(hits[0].Snippet, "world") {
			all, _ := w.projects[root+"\x00"+state].Store.VectorSearch(vec[0], 10)
			t.Fatalf("suffix hits=%+v all=%+v err=%v", hits, all, err)
		}
	}
	verify()
	w.close()
	w = newWorker()
	if _, err := w.query(ctx, request{Root: root, State: state, Operation: "status"}); err != nil {
		t.Fatal(err)
	}
	verify()
	if err := os.WriteFile(file, []byte("package sample\n// changed beacon\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := w.query(ctx, request{Root: root, State: state, Operation: "status"}); err != nil {
		t.Fatal(err)
	}
	hits, err := w.projects[root+"\x00"+state].Store.VectorSearch(vec[0], 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range hits {
		if strings.Contains(h.Snippet, "world") {
			t.Fatalf("stale window after edit: %+v", hits)
		}
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if _, err := w.query(ctx, request{Root: root, State: state, Operation: "status"}); err != nil {
		t.Fatal(err)
	}
	hits, err = w.projects[root+"\x00"+state].Store.VectorSearch(vec[0], 10)
	if err != nil || len(hits) != 0 {
		t.Fatalf("stale windows after delete: %+v err=%v", hits, err)
	}
}
