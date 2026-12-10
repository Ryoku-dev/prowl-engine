package application

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	contextpacket "github.com/neur0map/prowl/internal/context"
	"github.com/neur0map/prowl/internal/embed"
	"github.com/neur0map/prowl/internal/index"
)

func TestManagedProjectIndexesOutsideWorkspace(t *testing.T) {
	isolateApplicationBrain(t)
	root := t.TempDir()
	state := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "sample.go"), []byte("package sample\nfunc Lantern() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	project, err := OpenManagedProject(context.Background(), root, state)
	if err != nil {
		t.Fatal(err)
	}
	defer project.Close()
	results, err := project.Query.FindSymbol("Lantern")
	if err != nil || len(results) != 1 {
		t.Fatalf("find symbol: %#v, %v", results, err)
	}
	hits, err := project.Query.SimilarCode(context.Background(), "Lantern")
	if err != nil || len(hits) == 0 {
		t.Fatalf("semantic search: %#v, %v", hits, err)
	}
	model, err := project.Store.GetMeta("embed_model")
	if err != nil || model != embed.ModelName {
		t.Fatalf("embedding model = %q, %v", model, err)
	}
	remaining, err := project.Store.CountChunksWithoutVectors()
	if err != nil || remaining != 0 || project.InitialRefresh.EmbeddingError != nil {
		t.Fatalf("vectors remaining = %d, error = %v, refresh = %+v", remaining, err, project.InitialRefresh)
	}
	if _, err := os.Stat(filepath.Join(root, ".prowl")); !os.IsNotExist(err) {
		t.Fatalf("project workspace was modified: %v", err)
	}
}

func TestManagedProjectReadsExistingKnowledgeWithoutChangingIt(t *testing.T) {
	isolateApplicationBrain(t)
	root, state := t.TempDir(), t.TempDir()
	knowledgeDir := filepath.Join(root, ".prowl", "knowledge")
	if err := os.MkdirAll(knowledgeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(knowledgeDir, "decision.md")
	original := []byte("---\ntype: Decision\ntitle: Lantern protocol\ndescription: Lantern protocol keeps the beacon lit.\nprowl:\n  id: lantern\n---\n\nThe lantern remains lit.\n")
	if err := os.WriteFile(file, original, 0o600); err != nil {
		t.Fatal(err)
	}
	managedDir := filepath.Join(state, "knowledge")
	if err := os.MkdirAll(managedDir, 0o700); err != nil {
		t.Fatal(err)
	}
	managed := []byte("---\ntype: Decision\ntitle: Lantern protocol revised\ndescription: Lantern protocol uses a different managed decision.\nprowl:\n  id: lantern\n---\n\nA distinct decision.\n")
	if err := os.WriteFile(filepath.Join(managedDir, "decision.md"), managed, 0o600); err != nil {
		t.Fatal(err)
	}
	project, err := OpenManagedProject(context.Background(), root, state)
	if err != nil {
		t.Fatal(err)
	}
	defer project.Close()
	packet, err := project.Context.Search(contextpacket.Request{Question: "Lantern protocol", Mode: contextpacket.ModeCompact, BudgetTokens: 1800})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	foundManaged := false
	for _, item := range packet.Items {
		if strings.HasPrefix(item.ID, "concept:external:0:lantern") {
			found = true
		}
		if item.ID == "concept:lantern" {
			foundManaged = true
		}
	}
	if !found || !foundManaged {
		t.Fatalf("knowledge sources missing or collided: %+v", packet)
	}
	contents, err := os.ReadFile(file)
	if err != nil || string(contents) != string(original) {
		t.Fatalf("existing knowledge changed: %v", err)
	}
}

func TestManagedProjectAnswersBeforeDrainingVectors(t *testing.T) {
	isolateApplicationBrain(t)
	previous := managedVectorBudget
	managedVectorBudget = index.VectorBudget{MaxChunks: 1}
	t.Cleanup(func() { managedVectorBudget = previous })
	root, state := t.TempDir(), t.TempDir()
	for _, name := range []string{"alpha", "beta", "gamma"} {
		source := "package sample\nfunc " + strings.ToUpper(name[:1]) + name[1:] + "Lantern() int { return 42 }\n"
		if err := os.WriteFile(filepath.Join(root, name+".go"), []byte(source), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	project, err := OpenManagedProject(context.Background(), root, state)
	if err != nil {
		t.Fatal(err)
	}
	defer project.Close()
	if results, err := project.Query.FindSymbol("BetaLantern"); err != nil || len(results) != 1 {
		t.Fatalf("find symbol: %#v, %v", results, err)
	}
	remaining, err := project.Store.CountChunksWithoutVectors()
	if err != nil || remaining == 0 {
		t.Fatalf("opening a managed project drained the embedding backlog: remaining = %d, %v", remaining, err)
	}
	if _, err := project.BuildSemanticIndex(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if remaining, err := project.Store.CountChunksWithoutVectors(); err != nil || remaining != 0 {
		t.Fatalf("background drain left %d chunks, %v", remaining, err)
	}
	if !project.Store.VectorsComplete() {
		t.Fatal("drained backlog is not marked complete")
	}
}
