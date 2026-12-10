package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestWorkerDrainsVectorBacklogBetweenRequests(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "lantern.go"), []byte("package demo\nfunc Lantern() int { return 42 }\n"), 0600); err != nil {
		t.Fatal(err)
	}
	w := newWorker()
	defer w.close()
	req := request{Root: root, State: state, Operation: "find", Query: "Lantern"}
	if _, err := w.query(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	project := w.projects[root+"\x00"+state]
	if err := project.Store.ResetVectors(); err != nil {
		t.Fatal(err)
	}
	w.startDrain(project)
	drained := w.drained
	if drained == nil {
		t.Fatal("an incomplete vector backlog did not start a drain")
	}
	<-drained
	if remaining, err := project.Store.CountChunksWithoutVectors(); err != nil || remaining != 0 || !project.Store.VectorsComplete() {
		t.Fatalf("drain left %d chunks, %v", remaining, err)
	}
	if _, err := w.query(context.Background(), req); err != nil {
		t.Fatal(err)
	}
}
