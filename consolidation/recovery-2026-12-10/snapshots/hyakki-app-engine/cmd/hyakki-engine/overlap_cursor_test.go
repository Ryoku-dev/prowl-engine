package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/neur0map/prowl/internal/store"
)

func TestWorkerCursorOverlappingChunks(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	for name, source := range map[string]string{
		"def.ts":    "export function Save() {}\n",
		"caller.ts": "Save();\nSave();\nSave();\nSave();\n",
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(source), 0600); err != nil {
			t.Fatal(err)
		}
	}
	w := newWorker()
	defer w.close()
	if _, err := w.query(context.Background(), request{Root: root, State: state, Operation: "status"}); err != nil {
		t.Fatal(err)
	}
	project := w.projects[root+"\x00"+state]
	if project == nil {
		t.Fatal("worker project missing")
	}
	fileID, err := project.Store.FileID("caller.ts")
	if err != nil {
		t.Fatal(err)
	}
	g, err := project.Store.BeginGeneration(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if err := g.Store.ReplaceFileGraph(fileID, nil, nil, nil, []store.Chunk{
		{StartLine: 1, EndLine: 3, Text: "Save();\nSave();\nSave();"},
		{StartLine: 1, EndLine: 2, Text: "Save();\nSave();"},
		{StartLine: 2, EndLine: 4, Text: "Save();\nSave();\nSave();"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := g.Commit(); err != nil {
		t.Fatal(err)
	}
	type page struct {
		Generation string            `json:"generation"`
		NextCursor string            `json:"next_cursor"`
		NextOffset *int              `json:"next_offset"`
		CallSites  []json.RawMessage `json:"call_sites"`
	}
	read := func(req request) page {
		t.Helper()
		result, err := w.query(context.Background(), req)
		if err != nil {
			t.Fatal(err)
		}
		var got page
		if err := json.Unmarshal(result.Result, &got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	first := read(request{Root: root, State: state, Operation: "references", Query: "Save", ReferenceLimit: 1})
	if first.NextCursor == "" || first.NextOffset == nil || len(first.CallSites) != 1 {
		t.Fatalf("first %+v", first)
	}
	cursor, offset, count := first.NextCursor, *first.NextOffset, 1
	for cursor != "" {
		got := read(request{Root: root, State: state, Operation: "references", Query: "Save", ReferenceLimit: 1, ReferenceCursor: cursor})
		want := read(request{Root: root, State: state, Operation: "references", Query: "Save", ReferenceLimit: 1, ReferenceOffset: offset, ReferenceGeneration: first.Generation})
		if !reflect.DeepEqual(got.CallSites, want.CallSites) {
			t.Fatalf("cursor %+v vs offset %+v", got, want)
		}
		count += len(got.CallSites)
		cursor = got.NextCursor
		if got.NextOffset != nil {
			offset = *got.NextOffset
		}
	}
	if count != 4 {
		t.Fatalf("got %d calls, want 4", count)
	}
}

func TestWorkerCursorSameLineCalls(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	for name, source := range map[string]string{
		"def.ts":    "export function Save() {}\n",
		"caller.ts": "Save(); Save(); Save();\n",
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(source), 0600); err != nil {
			t.Fatal(err)
		}
	}
	w := newWorker()
	defer w.close()
	read := func(cursor string) struct {
		NextCursor string `json:"next_cursor"`
		CallSites  []struct {
			Column int `json:"column"`
		} `json:"call_sites"`
	} {
		t.Helper()
		result, err := w.query(context.Background(), request{Root: root, State: state, Operation: "references", Query: "Save", ReferenceLimit: 1, ReferenceCursor: cursor})
		if err != nil {
			t.Fatal(err)
		}
		var got struct {
			NextCursor string `json:"next_cursor"`
			CallSites  []struct {
				Column int `json:"column"`
			} `json:"call_sites"`
		}
		if err := json.Unmarshal(result.Result, &got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	cursor := ""
	for _, want := range []int{1, 9, 17} {
		page := read(cursor)
		if len(page.CallSites) != 1 || page.CallSites[0].Column != want {
			t.Fatalf("page %+v, want column %d", page, want)
		}
		cursor = page.NextCursor
	}
	if cursor != "" {
		t.Fatal("unexpected extra page")
	}
}
