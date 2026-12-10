package knowledge_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neur0map/prowl/internal/knowledge"
	"github.com/neur0map/prowl/internal/knowledge/okfv01"
)

func notebookFixture(t *testing.T) (*knowledge.Notebook, string) {
	t.Helper()
	root := filepath.Join(t.TempDir(), "notes")
	n, err := knowledge.OpenNotebook(context.Background(), root, okfv01.Codec{}, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = n.Close() })
	return n, root
}

func putNotebook(t *testing.T, n *knowledge.Notebook, path string, kind knowledge.NotebookKind, body string) {
	t.Helper()
	_, err := n.Upsert(context.Background(), knowledge.NotebookNote{Path: path, Kind: kind, Document: &knowledge.Document{Type: "Playbook", Title: "Notebook test", Body: []byte(body), Prowl: knowledge.Metadata{ID: path}}})
	if err != nil {
		t.Fatal(err)
	}
}

func notebookBytes(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func notebookWriteBytes(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestNotebookDurablePreservesHumanBytesAndDetectsGeneratedEdits(t *testing.T) {
	n, root := notebookFixture(t)
	ctx := context.Background()
	path := filepath.Join(root, "durable", "recipe.md")
	putNotebook(t, n, "durable/recipe.md", knowledge.NotebookDurable, "first generated paragraph")
	original := notebookBytes(t, path)
	// Preserve YAML comments, user metadata, title edits, and both body margins
	// byte-for-byte, rather than just round-tripping their semantic YAML values.
	edited := bytes.Replace(original, []byte("---\n"), []byte("---\n# owner comment\ncustom: 'keep exact quotes'\n"), 1)
	edited = bytes.Replace(edited, []byte("title: Notebook test"), []byte("title: My handwritten title"), 1)
	edited = bytes.Replace(edited, []byte("<!-- prowl:note:start -->"), []byte("Human introduction.\n\n<!-- prowl:note:start -->"), 1)
	edited = append(edited, []byte("\n## Personal annotations\nDo not reconstruct me.\n")...)
	notebookWriteBytes(t, path, edited)
	putNotebook(t, n, "durable/recipe.md", knowledge.NotebookDurable, "second generated paragraph")
	want := bytes.Replace(edited, []byte("first generated paragraph"), []byte("second generated paragraph"), 1)
	if got := notebookBytes(t, path); !bytes.Equal(got, want) {
		t.Fatalf("human bytes changed:\n%s", got)
	}
	doc, err := n.Read(ctx, "durable/recipe.md")
	if err != nil {
		t.Fatal(err)
	}
	if doc.Title != "My handwritten title" || doc.Prowl.Source != "durable" || !bytes.Contains(doc.Body, []byte("Personal annotations")) {
		t.Fatalf("unexpected canonical note: %+v", doc)
	}
	conflict := bytes.Replace(want, []byte("second generated paragraph"), []byte("human correction inside generated block"), 1)
	notebookWriteBytes(t, path, conflict)
	_, err = n.Upsert(ctx, knowledge.NotebookNote{Path: "durable/recipe.md", Kind: knowledge.NotebookDurable, Document: &knowledge.Document{Type: "Playbook", Body: []byte("third"), Prowl: knowledge.Metadata{ID: "durable/recipe.md"}}})
	if !errors.Is(err, knowledge.ErrNotebookConflict) {
		t.Fatalf("expected generated edit conflict, got %v", err)
	}
	if !bytes.Equal(notebookBytes(t, path), conflict) {
		t.Fatal("conflicting human content was overwritten")
	}
	for _, relative := range []string{".", "durable"} {
		info, err := os.Stat(filepath.Join(root, relative))
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0700 {
			t.Fatalf("directory mode %o", info.Mode().Perm())
		}
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("note mode %o", info.Mode().Perm())
	}
}

func TestNotebookAutomaticHumanEditNeverOverwrittenOrForgotten(t *testing.T) {
	n, root := notebookFixture(t)
	ctx := context.Background()
	putNotebook(t, n, "learned/observation.md", knowledge.NotebookAutomatic, "observed first")
	putNotebook(t, n, "learned/observation.md", knowledge.NotebookAutomatic, "observed second")
	path := filepath.Join(root, "learned", "observation.md")
	edited := append(notebookBytes(t, path), []byte("\nOwner annotation outside generated content.\n")...)
	notebookWriteBytes(t, path, edited)
	_, err := n.Upsert(ctx, knowledge.NotebookNote{Path: "learned/observation.md", Kind: knowledge.NotebookAutomatic, Document: &knowledge.Document{Type: "Playbook", Body: []byte("third"), Prowl: knowledge.Metadata{ID: "learned/observation.md"}}})
	if !errors.Is(err, knowledge.ErrNotebookConflict) {
		t.Fatalf("automatic edit was not a conflict: %v", err)
	}
	if err := n.DeleteAutomatic(ctx, []string{"learned/observation.md"}); !errors.Is(err, knowledge.ErrNotebookConflict) {
		t.Fatalf("annotated automatic deletion: %v", err)
	}
	if !bytes.Equal(notebookBytes(t, path), edited) {
		t.Fatal("owner annotation lost")
	}
}

func TestNotebookRefusesUnownedLegacyAndAcceptedPolicy(t *testing.T) {
	n, root := notebookFixture(t)
	ctx := context.Background()
	legacy := []byte("---\ntype: Playbook\nprowl:\n  source: automatic\n  id: legacy.md\n---\nLegacy automatic-looking body\n")
	notebookWriteBytes(t, filepath.Join(root, "legacy.md"), legacy)
	_, err := n.Upsert(ctx, knowledge.NotebookNote{Path: "legacy.md", Kind: knowledge.NotebookAutomatic, Document: &knowledge.Document{Type: "Playbook", Body: []byte("replacement"), Prowl: knowledge.Metadata{ID: "legacy.md"}}})
	if !errors.Is(err, knowledge.ErrNotebookCollision) {
		t.Fatalf("legacy collision: %v", err)
	}
	if !bytes.Equal(notebookBytes(t, filepath.Join(root, "legacy.md")), legacy) {
		t.Fatal("unowned legacy note changed")
	}
	if _, err := n.Read(ctx, "legacy.md"); !errors.Is(err, knowledge.ErrNotebookCollision) {
		t.Fatalf("unowned read: %v", err)
	}
	_, err = n.Upsert(ctx, knowledge.NotebookNote{Path: "policy.md", Kind: knowledge.NotebookDurable, Document: &knowledge.Document{Type: "Playbook", Prowl: knowledge.Metadata{Status: "accepted"}}})
	if err == nil {
		t.Fatal("accepted policy was made notebook-owned")
	}
	docs, err := n.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(docs) != 0 {
		t.Fatalf("unowned note listed: %+v", docs)
	}
}

func TestNotebookSelectiveExportAndForgetNeverWalkVault(t *testing.T) {
	n, root := notebookFixture(t)
	ctx := context.Background()
	putNotebook(t, n, "learned/a.md", knowledge.NotebookAutomatic, "automatic a")
	putNotebook(t, n, "learned/b.md", knowledge.NotebookAutomatic, "automatic b")
	putNotebook(t, n, "durable.md", knowledge.NotebookDurable, "explicit durable")
	if err := os.Mkdir(filepath.Join(root, ".obsidian"), 0700); err != nil {
		t.Fatal(err)
	}
	settings := filepath.Join(root, ".obsidian", "app.json")
	notebookWriteBytes(t, settings, []byte("owner sync settings"))
	notebookWriteBytes(t, filepath.Join(root, "unrelated.md"), []byte("not OKF; never read"))
	export := filepath.Join(t.TempDir(), "snapshot")
	if err := n.Export(ctx, export, nil); err == nil {
		t.Fatal("export without explicit selection succeeded")
	}
	if _, err := os.Stat(export); !os.IsNotExist(err) {
		t.Fatalf("empty selection materialized destination: %v", err)
	}
	if err := n.Export(ctx, export, []string{"learned/a.md", "durable.md"}); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"learned/a.md", "durable.md"} {
		if !bytes.Equal(notebookBytes(t, filepath.Join(export, path)), notebookBytes(t, filepath.Join(root, path))) {
			t.Fatalf("export mismatch: %s", path)
		}
	}
	for _, path := range []string{"learned/b.md", "unrelated.md", ".obsidian", ".prowl-notebook.json"} {
		if _, err := os.Stat(filepath.Join(export, path)); !os.IsNotExist(err) {
			t.Fatalf("export leaked %s: %v", path, err)
		}
	}
	if err := n.Export(ctx, export, []string{"learned/a.md"}); !errors.Is(err, knowledge.ErrNotebookCollision) {
		t.Fatalf("export collision: %v", err)
	}
	if err := n.DeleteAutomatic(ctx, []string{"learned/a.md", "durable.md"}); !errors.Is(err, knowledge.ErrNotebookConflict) {
		t.Fatalf("durable deletion: %v", err)
	}
	if _, err := n.Read(ctx, "learned/a.md"); err != nil {
		t.Fatalf("preflight deleted a prefix: %v", err)
	}
	if err := n.DeleteAutomatic(ctx, []string{"learned/a.md"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "learned/a.md")); !os.IsNotExist(err) {
		t.Fatalf("selected automatic note not removed: %v", err)
	}
	if _, err := n.Read(ctx, "learned/b.md"); err != nil {
		t.Fatal(err)
	}
	if _, err := n.Read(ctx, "durable.md"); err != nil {
		t.Fatal(err)
	}
	if string(notebookBytes(t, settings)) != "owner sync settings" {
		t.Fatal(".obsidian changed")
	}
}

func TestNotebookRelocationCollisionPreviewIsNonMutating(t *testing.T) {
	n, root := notebookFixture(t)
	putNotebook(t, n, "learned/a.md", knowledge.NotebookAutomatic, "original")
	destination := t.TempDir()
	if err := os.Mkdir(filepath.Join(destination, "learned"), 0700); err != nil {
		t.Fatal(err)
	}
	collision := filepath.Join(destination, "learned", "a.md")
	notebookWriteBytes(t, collision, []byte("owner file"))
	plan, err := n.PreviewRelocation(context.Background(), destination)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Collisions) != 1 || plan.Collisions[0] != "learned/a.md" {
		t.Fatalf("wrong collision plan: %+v", plan)
	}
	called := false
	_, err = n.Relocate(context.Background(), destination, func(context.Context, string, string) error { called = true; return nil })
	if !errors.Is(err, knowledge.ErrNotebookCollision) || called {
		t.Fatalf("collision publication: %v, %v", err, called)
	}
	if string(notebookBytes(t, collision)) != "owner file" {
		t.Fatal("unowned collision overwritten")
	}
	if _, err := n.Read(context.Background(), "learned/a.md"); err != nil {
		t.Fatalf("collision froze source: %v", err)
	}
	if _, err := os.Stat(filepath.Join(destination, ".prowl-notebook.json")); !os.IsNotExist(err) {
		t.Fatalf("preview/failed relocation claimed destination: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "learned/a.md")); err != nil {
		t.Fatal(err)
	}
}

func TestNotebookRelocationCrashRetryFromPublishedStagingRoot(t *testing.T) {
	n, root := notebookFixture(t)
	putNotebook(t, n, "learned/a.md", knowledge.NotebookAutomatic, "automatic")
	putNotebook(t, n, "durable.md", knowledge.NotebookDurable, "generated")
	durable := append(notebookBytes(t, filepath.Join(root, "durable.md")), []byte("\nUser vault annotation\n")...)
	notebookWriteBytes(t, filepath.Join(root, "durable.md"), durable)
	notebookWriteBytes(t, filepath.Join(root, "unrelated.md"), []byte("source unrelated"))
	vault := t.TempDir()
	if err := os.Mkdir(filepath.Join(vault, ".obsidian"), 0700); err != nil {
		t.Fatal(err)
	}
	settings := filepath.Join(vault, ".obsidian", "sync.json")
	notebookWriteBytes(t, settings, []byte("external sync owner setting"))
	destination := filepath.Join(vault, "Dedicated Prowl Notes")
	if err := os.Mkdir(destination, 0700); err != nil {
		t.Fatal(err)
	}
	notebookWriteBytes(t, filepath.Join(destination, "unrelated.md"), []byte("destination unrelated"))
	plan, err := n.PreviewRelocation(context.Background(), destination)
	if err != nil || len(plan.Collisions) != 0 {
		t.Fatalf("preview: %+v, %v", plan, err)
	}
	canonical := root
	ctx, cancel := context.WithCancel(context.Background())
	_, err = n.Relocate(ctx, destination, func(_ context.Context, old, next string) error {
		if old != canonical || next != destination {
			t.Fatalf("wrong registry publication %s -> %s", old, next)
		}
		canonical = next // simulate an atomic registry commit, then a process loss
		cancel()
		return context.Canceled
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("interrupted publication: %v", err)
	}
	if canonical != destination {
		t.Fatal("callback did not publish")
	}
	if _, err := n.Read(context.Background(), "durable.md"); !errors.Is(err, knowledge.ErrNotebookMoving) {
		t.Fatalf("source writable during relocation: %v", err)
	}
	staging, err := knowledge.OpenNotebook(context.Background(), canonical, okfv01.Codec{}, false)
	if err != nil {
		t.Fatal(err)
	}
	defer staging.Close()
	if _, err := staging.Read(context.Background(), "durable.md"); !errors.Is(err, knowledge.ErrNotebookMoving) {
		t.Fatalf("staging writable: %v", err)
	}
	recovered, err := staging.RecoverRelocation(context.Background(), func(_ context.Context, old, next string) error {
		if canonical == next {
			return nil
		} // idempotent compare-and-publish
		if canonical != old {
			return errors.New("registry conflict")
		}
		canonical = next
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer recovered.Close()
	if recovered.Root() != destination {
		t.Fatalf("canonical root %s", recovered.Root())
	}
	if !bytes.Equal(notebookBytes(t, filepath.Join(destination, "durable.md")), durable) {
		t.Fatal("durable annotations lost during relocation")
	}
	if _, err := recovered.Read(context.Background(), "learned/a.md"); err != nil {
		t.Fatal(err)
	}
	if _, err := n.Read(context.Background(), "durable.md"); !errors.Is(err, knowledge.ErrNotebookRetired) {
		t.Fatalf("old notebook not retired: %v", err)
	}
	for _, path := range []string{"learned/a.md", "durable.md"} {
		if _, err := os.Stat(filepath.Join(root, path)); !os.IsNotExist(err) {
			t.Fatalf("second canonical copy retained for %s: %v", path, err)
		}
	}
	if string(notebookBytes(t, filepath.Join(root, "unrelated.md"))) != "source unrelated" || string(notebookBytes(t, filepath.Join(destination, "unrelated.md"))) != "destination unrelated" {
		t.Fatal("unrelated content changed")
	}
	if string(notebookBytes(t, settings)) != "external sync owner setting" {
		t.Fatal("vault settings changed")
	}
	putNotebook(t, recovered, "learned/a.md", knowledge.NotebookAutomatic, "canonical update")
	// Idempotent post-cleanup retry must not rerun the registry callback.
	again, err := n.Relocate(context.Background(), destination, func(context.Context, string, string) error { t.Fatal("repeated publication"); return nil })
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
}

func TestNotebookRejectsUnsafePathsSymlinksAndSpecialFiles(t *testing.T) {
	n, root := notebookFixture(t)
	ctx := context.Background()
	outside := t.TempDir()
	secret := filepath.Join(outside, "owner.md")
	notebookWriteBytes(t, secret, []byte("outside owner content"))
	if err := os.Symlink(outside, filepath.Join(root, "escape")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(root, "link.md")); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"../owner.md", ".obsidian/app.md", "escape/owner.md", "link.md", "a/../b.md", "/absolute.md", "a\\b.md"} {
		_, err := n.Upsert(ctx, knowledge.NotebookNote{Path: path, Kind: knowledge.NotebookAutomatic, Document: &knowledge.Document{Type: "Playbook", Body: []byte("overwrite")}})
		if err == nil {
			t.Fatalf("unsafe path accepted: %s", path)
		}
	}
	if string(notebookBytes(t, secret)) != "outside owner content" {
		t.Fatal("symlink escaped notebook")
	}
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(root, alias); err != nil {
		t.Fatal(err)
	}
	if opened, err := knowledge.OpenNotebook(ctx, alias, okfv01.Codec{}, false); err == nil {
		opened.Close()
		t.Fatal("symlink notebook root accepted")
	}
	if _, err := n.PreviewRelocation(ctx, filepath.Join(root, ".obsidian")); err == nil {
		t.Fatal(".obsidian destination accepted")
	}
	mkfifo, err := exec.LookPath("mkfifo")
	if err != nil {
		t.Skip("mkfifo unavailable")
	}
	fifo := filepath.Join(root, "pipe.md")
	if output, err := exec.Command(mkfifo, fifo).CombinedOutput(); err != nil {
		t.Fatalf("mkfifo: %s: %v", output, err)
	}
	_, err = n.Upsert(ctx, knowledge.NotebookNote{Path: "pipe.md", Kind: knowledge.NotebookAutomatic, Document: &knowledge.Document{Type: "Playbook", Body: []byte("unsafe")}})
	if err == nil {
		t.Fatal("FIFO accepted")
	}
	// Listing must not open an unrelated FIFO or symlink at all.
	if _, err := n.List(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestNotebookNoCreateCancellationAndOversizedContent(t *testing.T) {
	root := filepath.Join(t.TempDir(), "missing")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := knowledge.OpenNotebook(ctx, root, okfv01.Codec{}, true); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled create: %v", err)
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatalf("cancelled create left root: %v", err)
	}
	if _, err := knowledge.OpenNotebook(context.Background(), root, okfv01.Codec{}, false); !os.IsNotExist(err) {
		t.Fatalf("no-create: %v", err)
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatalf("no-create left root: %v", err)
	}
	n, actual := notebookFixture(t)
	putNotebook(t, n, "automatic.md", knowledge.NotebookAutomatic, "bounded")
	if err := n.DeleteAutomatic(ctx, []string{"automatic.md"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled delete: %v", err)
	}
	if _, err := n.Read(context.Background(), "automatic.md"); err != nil {
		t.Fatal(err)
	}
	large := []byte(strings.Repeat("x", int(knowledge.MaxDocumentBytes)+1))
	notebookWriteBytes(t, filepath.Join(actual, "automatic.md"), large)
	if _, err := n.Read(context.Background(), "automatic.md"); err == nil {
		t.Fatal("oversized canonical note read")
	}
	_, err := n.Upsert(context.Background(), knowledge.NotebookNote{Path: "large.md", Kind: knowledge.NotebookAutomatic, Document: &knowledge.Document{Type: "Playbook", Body: large}})
	if err == nil {
		t.Fatal("oversized note written")
	}
	if _, err := os.Stat(filepath.Join(actual, "large.md")); !os.IsNotExist(err) {
		t.Fatalf("oversized write left note: %v", err)
	}
}

func TestNotebookInterruptedNoteManifestCommitsRecoverBothSides(t *testing.T) {
	for _, written := range []bool{false, true} {
		name := "before-note-publication"
		if written {
			name = "after-note-publication"
		}
		t.Run(name, func(t *testing.T) {
			n, root := notebookFixture(t)
			putNotebook(t, n, "automatic.md", knowledge.NotebookAutomatic, "old generated body")
			path := filepath.Join(root, "automatic.md")
			before := notebookBytes(t, path)
			after := bytes.Replace(before, []byte("old generated body"), []byte("new generated body"), 1)
			digest := func(data []byte) string { hash := sha256.Sum256(data); return hex.EncodeToString(hash[:]) }
			manifestPath := filepath.Join(root, ".prowl-notebook.json")
			var manifest map[string]any
			if err := json.Unmarshal(notebookBytes(t, manifestPath), &manifest); err != nil {
				t.Fatal(err)
			}
			entries := manifest["notes"].(map[string]any)
			oldEntry := entries["automatic.md"].(map[string]any)
			nextEntry := map[string]any{"kind": oldEntry["kind"], "id": oldEntry["id"], "hash": digest(after)}
			manifest["pending"] = map[string]any{"path": "automatic.md", "before": digest(before), "after": digest(after), "entry": nextEntry}
			data, err := json.Marshal(manifest)
			if err != nil {
				t.Fatal(err)
			}
			notebookWriteBytes(t, manifestPath, data)
			if written {
				notebookWriteBytes(t, path, after)
			}
			// A new process/handle sees only the persisted journal and canonical
			// bytes. It must roll back intent or complete ownership publication.
			reopened, err := knowledge.OpenNotebook(context.Background(), root, okfv01.Codec{}, false)
			if err != nil {
				t.Fatal(err)
			}
			defer reopened.Close()
			doc, err := reopened.Read(context.Background(), "automatic.md")
			if err != nil {
				t.Fatal(err)
			}
			expected := "old generated body"
			if written {
				expected = "new generated body"
			}
			if !bytes.Contains(doc.Body, []byte(expected)) {
				t.Fatalf("recovery lost canonical state: %s", doc.Body)
			}
			putNotebook(t, reopened, "automatic.md", knowledge.NotebookAutomatic, "subsequent update")
			doc, err = n.Read(context.Background(), "automatic.md")
			if err != nil || !bytes.Contains(doc.Body, []byte("subsequent update")) {
				t.Fatalf("stale handle recovery: %+v, %v", doc, err)
			}
		})
	}
}

func TestNotebookRelocationDoesNotOverwriteEditedStagingCopy(t *testing.T) {
	n, root := notebookFixture(t)
	putNotebook(t, n, "automatic.md", knowledge.NotebookAutomatic, "source generated")
	destination := t.TempDir()
	stop := errors.New("simulated interruption before registry commit")
	_, err := n.Relocate(context.Background(), destination, func(context.Context, string, string) error { return stop })
	if !errors.Is(err, stop) {
		t.Fatalf("interruption: %v", err)
	}
	path := filepath.Join(destination, "automatic.md")
	edited := append(notebookBytes(t, path), []byte("\nHuman changed staging file\n")...)
	notebookWriteBytes(t, path, edited)
	called := false
	_, err = n.Relocate(context.Background(), destination, func(context.Context, string, string) error { called = true; return nil })
	if !errors.Is(err, knowledge.ErrNotebookConflict) || called {
		t.Fatalf("edited staging publication: %v, %v", err, called)
	}
	if !bytes.Equal(notebookBytes(t, path), edited) {
		t.Fatal("staging human edit overwritten")
	}
	if !bytes.Contains(notebookBytes(t, filepath.Join(root, "automatic.md")), []byte("source generated")) {
		t.Fatal("source deleted before successful publication")
	}
}

func TestNotebookOwnedFileReplacementCannotEscape(t *testing.T) {
	n, root := notebookFixture(t)
	putNotebook(t, n, "automatic.md", knowledge.NotebookAutomatic, "owned")
	path := filepath.Join(root, "automatic.md")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "outside.md")
	notebookWriteBytes(t, outside, []byte("owner outside"))
	if err := os.Symlink(outside, path); err != nil {
		t.Fatal(err)
	}
	if _, err := n.Read(context.Background(), "automatic.md"); err == nil {
		t.Fatal("owned path followed a replacement symlink")
	}
	if err := n.DeleteAutomatic(context.Background(), []string{"automatic.md"}); err == nil {
		t.Fatal("owned deletion followed a replacement symlink")
	}
	if string(notebookBytes(t, outside)) != "owner outside" {
		t.Fatal("outside content changed")
	}
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("replacement symlink deleted: %v", err)
	}
}

func TestNotebookUpsertOwnershipIDBoundaryDoesNotCorruptManifest(t *testing.T) {
	for _, kind := range []knowledge.NotebookKind{knowledge.NotebookAutomatic, knowledge.NotebookDurable} {
		t.Run(string(kind), func(t *testing.T) {
			n, root := notebookFixture(t)
			ctx := context.Background()
			putNotebook(t, n, "existing.md", knowledge.NotebookAutomatic, "existing canonical note")
			id := strings.Repeat("i", 1024)
			note := knowledge.NotebookNote{
				Path: "boundary.md",
				Kind: kind,
				Document: &knowledge.Document{
					Type:  "Playbook",
					Body:  []byte("valid boundary note"),
					Prowl: knowledge.Metadata{ID: id},
				},
			}
			doc, err := n.Upsert(ctx, note)
			if err != nil {
				t.Fatal(err)
			}
			if doc.Prowl.ID != id {
				t.Fatal("1024-byte ownership ID was not preserved")
			}
			manifestPath := filepath.Join(root, ".prowl-notebook.json")
			manifest := notebookBytes(t, manifestPath)
			existing := notebookBytes(t, filepath.Join(root, "existing.md"))
			note.Path = "rejected.md"
			note.Document.Prowl.ID = id + "i"
			if _, err := n.Upsert(ctx, note); err == nil {
				t.Fatal("1025-byte ownership ID accepted")
			}
			if !bytes.Equal(notebookBytes(t, manifestPath), manifest) {
				t.Fatal("rejected ID changed the ownership manifest or mutation journal")
			}
			if !bytes.Equal(notebookBytes(t, filepath.Join(root, "existing.md")), existing) {
				t.Fatal("rejected ID changed an existing canonical note")
			}
			if _, err := os.Stat(filepath.Join(root, "rejected.md")); !os.IsNotExist(err) {
				t.Fatalf("rejected ID persisted a note: %v", err)
			}
			reopened, err := knowledge.OpenNotebook(ctx, root, okfv01.Codec{}, false)
			if err != nil {
				t.Fatal(err)
			}
			defer reopened.Close()
			doc, err = reopened.Read(ctx, "boundary.md")
			if err != nil || doc.Prowl.ID != id {
				t.Fatalf("boundary note unreadable after reopen: %+v, %v", doc, err)
			}
			if _, err := reopened.Read(ctx, "existing.md"); err != nil {
				t.Fatal(err)
			}
			putNotebook(t, reopened, "subsequent.md", knowledge.NotebookAutomatic, "still writable")
		})
	}
}

func TestNotebookRelocationDestinationRecoveryRetainsSourceCleanupTrail(t *testing.T) {
	for _, cutpoint := range []string{"before-source-cleanup", "during-source-cleanup", "after-source-tombstone"} {
		t.Run(cutpoint, func(t *testing.T) {
			n, root := notebookFixture(t)
			ctx := context.Background()
			putNotebook(t, n, "a.md", knowledge.NotebookAutomatic, "automatic source")
			putNotebook(t, n, "z.md", knowledge.NotebookDurable, "durable source")
			automaticPath := filepath.Join(root, "a.md")
			automatic := notebookBytes(t, automaticPath)
			durable := append(notebookBytes(t, filepath.Join(root, "z.md")), []byte("\nOwner durable annotation\n")...)
			notebookWriteBytes(t, filepath.Join(root, "z.md"), durable)
			destination := t.TempDir()
			canonical := root
			humanEdit := append(append([]byte(nil), automatic...), []byte("\nOwner edit after copy\n")...)
			_, err := n.Relocate(ctx, destination, func(_ context.Context, old, next string) error {
				if canonical != old {
					return errors.New("unexpected registry pointer")
				}
				canonical = next
				// Deterministically interrupt cleanup after successful publication:
				// the newly introduced human edit must be preserved, not removed.
				notebookWriteBytes(t, automaticPath, humanEdit)
				return nil
			})
			if !errors.Is(err, knowledge.ErrNotebookConflict) || canonical != destination {
				t.Fatalf("post-publication interruption: canonical=%s, err=%v", canonical, err)
			}
			if !bytes.Equal(notebookBytes(t, automaticPath), humanEdit) {
				t.Fatal("cleanup discarded the conflicting human edit")
			}
			published, err := knowledge.OpenNotebook(ctx, canonical, okfv01.Codec{}, false)
			if err != nil {
				t.Fatal(err)
			}
			defer published.Close()
			if _, err := n.Read(ctx, "a.md"); !errors.Is(err, knowledge.ErrNotebookRetired) {
				t.Fatalf("source was not retired after publication: %v", err)
			}
			if _, err := published.Read(ctx, "a.md"); !errors.Is(err, knowledge.ErrNotebookMoving) {
				t.Fatalf("destination lost its cleanup recovery journal: %v", err)
			}
			// The owner resolves the source conflict. The following cutpoints
			// model process loss using only the persisted manifests and files.
			notebookWriteBytes(t, automaticPath, automatic)
			if cutpoint != "before-source-cleanup" {
				if err := os.Remove(automaticPath); err != nil {
					t.Fatal(err)
				}
			}
			if cutpoint == "after-source-tombstone" {
				if err := os.Remove(filepath.Join(root, "z.md")); err != nil {
					t.Fatal(err)
				}
				manifestPath := filepath.Join(root, ".prowl-notebook.json")
				var manifest map[string]any
				if err := json.Unmarshal(notebookBytes(t, manifestPath), &manifest); err != nil {
					t.Fatal(err)
				}
				delete(manifest, "transfer")
				manifest["notes"] = map[string]any{}
				data, err := json.Marshal(manifest)
				if err != nil {
					t.Fatal(err)
				}
				notebookWriteBytes(t, manifestPath, data)
			}
			recovered, err := published.RecoverRelocation(ctx, func(context.Context, string, string) error {
				t.Fatal("durably published relocation repeated registry publication")
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			defer recovered.Close()
			for _, path := range []string{"a.md", "z.md"} {
				if _, err := recovered.Read(ctx, path); err != nil {
					t.Fatalf("recovered destination note %s: %v", path, err)
				}
				if _, err := os.Stat(filepath.Join(root, path)); !os.IsNotExist(err) {
					t.Fatalf("source note stranded after destination recovery: %s: %v", path, err)
				}
			}
			if !bytes.Equal(notebookBytes(t, filepath.Join(destination, "a.md")), automatic) ||
				!bytes.Equal(notebookBytes(t, filepath.Join(destination, "z.md")), durable) {
				t.Fatal("destination recovery changed canonical content or human annotations")
			}
			for _, notebookRoot := range []string{root, destination} {
				var manifest map[string]any
				if err := json.Unmarshal(notebookBytes(t, filepath.Join(notebookRoot, ".prowl-notebook.json")), &manifest); err != nil {
					t.Fatal(err)
				}
				if _, pending := manifest["transfer"]; pending {
					t.Fatalf("completed relocation retained a transfer journal: %s", notebookRoot)
				}
			}
			again, err := n.RecoverRelocation(ctx, func(context.Context, string, string) error {
				t.Fatal("completed source recovery repeated publication")
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			defer again.Close()
			if _, err := again.Read(ctx, "z.md"); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestNotebookReverseRelocationReusesOnlyCleanOwnedTombstone(t *testing.T) {
	n, managedRoot := notebookFixture(t)
	ctx := context.Background()
	putNotebook(t, n, "learned/a.md", knowledge.NotebookAutomatic, "managed automatic")
	putNotebook(t, n, "durable.md", knowledge.NotebookDurable, "managed durable")
	native := filepath.Join(managedRoot, "unrelated.md")
	notebookWriteBytes(t, native, []byte("managed owner file"))
	vaultRoot := t.TempDir()
	settingsRoot := filepath.Join(vaultRoot, ".obsidian")
	if err := os.Mkdir(settingsRoot, 0700); err != nil {
		t.Fatal(err)
	}
	settings := filepath.Join(settingsRoot, "sync.json")
	notebookWriteBytes(t, settings, []byte("owner sync configuration"))
	vaultNotes := filepath.Join(vaultRoot, "Prowl")
	if err := os.Mkdir(vaultNotes, 0700); err != nil {
		t.Fatal(err)
	}
	canonical := managedRoot
	publish := func(_ context.Context, old, next string) error {
		if canonical == next {
			return nil
		}
		if canonical != old {
			return errors.New("registry conflict")
		}
		canonical = next
		return nil
	}
	bound, err := n.Relocate(ctx, vaultNotes, publish)
	if err != nil {
		t.Fatal(err)
	}
	defer bound.Close()
	putNotebook(t, bound, "learned/a.md", knowledge.NotebookAutomatic, "vault automatic update")
	durable := append(notebookBytes(t, filepath.Join(vaultNotes, "durable.md")), []byte("\nHuman vault annotation\n")...)
	notebookWriteBytes(t, filepath.Join(vaultNotes, "durable.md"), durable)
	manifestPath := filepath.Join(managedRoot, ".prowl-notebook.json")
	tombstone := notebookBytes(t, manifestPath)
	collision := filepath.Join(managedRoot, "learned", "a.md")
	notebookWriteBytes(t, collision, []byte("new unrelated owner content"))
	plan, err := bound.PreviewRelocation(ctx, managedRoot)
	if err != nil || len(plan.Collisions) != 1 || plan.Collisions[0] != "learned/a.md" {
		t.Fatalf("reverse note collision preview: %+v, %v", plan, err)
	}
	if _, err := bound.Relocate(ctx, managedRoot, publish); !errors.Is(err, knowledge.ErrNotebookCollision) {
		t.Fatalf("occupied retired endpoint accepted: %v", err)
	}
	if canonical != vaultNotes || string(notebookBytes(t, collision)) != "new unrelated owner content" ||
		!bytes.Equal(notebookBytes(t, manifestPath), tombstone) {
		t.Fatal("refused reverse relocation mutated owner content, tombstone, or registry")
	}
	if err := os.Remove(collision); err != nil {
		t.Fatal(err)
	}
	plan, err = bound.PreviewRelocation(ctx, managedRoot)
	if err != nil || len(plan.Collisions) != 0 {
		t.Fatalf("clean matching tombstone collision: %+v, %v", plan, err)
	}
	unbound, err := bound.Relocate(ctx, managedRoot, publish)
	if err != nil {
		t.Fatal(err)
	}
	defer unbound.Close()
	if canonical != managedRoot || unbound.Root() != managedRoot {
		t.Fatal("reverse relocation did not restore the canonical managed root")
	}
	doc, err := unbound.Read(ctx, "learned/a.md")
	if err != nil || !bytes.Contains(doc.Body, []byte("vault automatic update")) {
		t.Fatalf("reverse relocation lost automatic update: %+v, %v", doc, err)
	}
	if !bytes.Equal(notebookBytes(t, filepath.Join(managedRoot, "durable.md")), durable) {
		t.Fatal("reverse relocation discarded human annotations")
	}
	if _, err := bound.Read(ctx, "durable.md"); !errors.Is(err, knowledge.ErrNotebookRetired) {
		t.Fatalf("vault copy remained editable: %v", err)
	}
	if _, err := os.Stat(filepath.Join(vaultNotes, "durable.md")); !os.IsNotExist(err) {
		t.Fatalf("vault canonical copy remained after unbinding: %v", err)
	}
	if string(notebookBytes(t, native)) != "managed owner file" ||
		string(notebookBytes(t, settings)) != "owner sync configuration" {
		t.Fatal("reverse relocation touched unrelated files or vault sync settings")
	}
	rebound, err := unbound.Relocate(ctx, vaultNotes, publish)
	if err != nil {
		t.Fatal(err)
	}
	defer rebound.Close()
	if _, err := rebound.Read(ctx, "durable.md"); err != nil {
		t.Fatal(err)
	}
}

func TestNotebookReverseRelocationRefusesForeignOrUnfinishedTombstone(t *testing.T) {
	for _, state := range []string{"foreign-id", "wrong-retirement-binding", "unfinished-ownership"} {
		t.Run(state, func(t *testing.T) {
			n, root := notebookFixture(t)
			putNotebook(t, n, "a.md", knowledge.NotebookAutomatic, "owned automatic")
			destination := t.TempDir()
			bound, err := n.Relocate(context.Background(), destination, func(context.Context, string, string) error { return nil })
			if err != nil {
				t.Fatal(err)
			}
			defer bound.Close()
			manifestPath := filepath.Join(root, ".prowl-notebook.json")
			var manifest map[string]any
			if err := json.Unmarshal(notebookBytes(t, manifestPath), &manifest); err != nil {
				t.Fatal(err)
			}
			switch state {
			case "foreign-id":
				id := manifest["id"].(string)
				if id[0] == '0' {
					manifest["id"] = "1" + id[1:]
				} else {
					manifest["id"] = "0" + id[1:]
				}
			case "wrong-retirement-binding":
				manifest["retired"] = filepath.Join(t.TempDir(), "other")
			case "unfinished-ownership":
				digest := sha256.Sum256([]byte("unfinished"))
				manifest["notes"] = map[string]any{
					"a.md": map[string]any{"kind": "automatic", "id": "a.md", "hash": hex.EncodeToString(digest[:])},
				}
			}
			data, err := json.Marshal(manifest)
			if err != nil {
				t.Fatal(err)
			}
			notebookWriteBytes(t, manifestPath, data)
			plan, err := bound.PreviewRelocation(context.Background(), root)
			if err != nil || len(plan.Collisions) != 1 || plan.Collisions[0] != ".prowl-notebook.json" {
				t.Fatalf("invalid retired endpoint preview: %+v, %v", plan, err)
			}
			called := false
			_, err = bound.Relocate(context.Background(), root, func(context.Context, string, string) error {
				called = true
				return nil
			})
			if !errors.Is(err, knowledge.ErrNotebookCollision) || called {
				t.Fatalf("invalid retired endpoint publication: %v, called=%v", err, called)
			}
			if !bytes.Equal(notebookBytes(t, manifestPath), data) {
				t.Fatal("unowned or unfinished tombstone was overwritten")
			}
			if _, err := bound.Read(context.Background(), "a.md"); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestNotebookReverseRelocationRecoversFromEitherDestinationJournal(t *testing.T) {
	for _, cutpoint := range []string{"before-destination-journal", "after-registry-publication"} {
		t.Run(cutpoint, func(t *testing.T) {
			n, root := notebookFixture(t)
			ctx := context.Background()
			putNotebook(t, n, "a.md", knowledge.NotebookAutomatic, "roundtrip automatic")
			vaultNotes := t.TempDir()
			canonical := root
			publish := func(_ context.Context, old, next string) error {
				if canonical == next {
					return nil
				}
				if canonical != old {
					return errors.New("registry conflict")
				}
				canonical = next
				return nil
			}
			bound, err := n.Relocate(ctx, vaultNotes, publish)
			if err != nil {
				t.Fatal(err)
			}
			defer bound.Close()
			if cutpoint == "before-destination-journal" {
				manifestPath := filepath.Join(vaultNotes, ".prowl-notebook.json")
				var manifest map[string]any
				if err := json.Unmarshal(notebookBytes(t, manifestPath), &manifest); err != nil {
					t.Fatal(err)
				}
				digest := sha256.Sum256(notebookBytes(t, filepath.Join(vaultNotes, "a.md")))
				manifest["transfer"] = map[string]any{
					"source": vaultNotes, "destination": root, "id": manifest["id"],
					"phase": "copying", "files": map[string]string{"a.md": hex.EncodeToString(digest[:])},
				}
				data, err := json.Marshal(manifest)
				if err != nil {
					t.Fatal(err)
				}
				notebookWriteBytes(t, manifestPath, data)
			} else {
				stop := errors.New("simulated crash after reverse publication")
				_, err := bound.Relocate(ctx, root, func(ctx context.Context, old, next string) error {
					if err := publish(ctx, old, next); err != nil {
						return err
					}
					return stop
				})
				if !errors.Is(err, stop) {
					t.Fatalf("reverse relocation interruption: %v", err)
				}
			}
			recovered, err := n.RecoverRelocation(ctx, publish)
			if err != nil {
				t.Fatal(err)
			}
			defer recovered.Close()
			if canonical != root || recovered.Root() != root {
				t.Fatal("reverse destination recovery did not restore the managed canonical location")
			}
			if _, err := recovered.Read(ctx, "a.md"); err != nil {
				t.Fatal(err)
			}
			if _, err := bound.Read(ctx, "a.md"); !errors.Is(err, knowledge.ErrNotebookRetired) {
				t.Fatalf("reverse recovery left source editable: %v", err)
			}
			if _, err := os.Stat(filepath.Join(vaultNotes, "a.md")); !os.IsNotExist(err) {
				t.Fatalf("reverse recovery stranded source content: %v", err)
			}
		})
	}
}

func notebookInterruptedRelocation(t *testing.T) (*knowledge.Notebook, string, *knowledge.Notebook, string) {
	t.Helper()
	n, source := notebookFixture(t)
	putNotebook(t, n, "a.md", knowledge.NotebookAutomatic, "private automatic")
	putNotebook(t, n, "z.md", knowledge.NotebookDurable, "durable generated")
	durablePath := filepath.Join(source, "z.md")
	notebookWriteBytes(t, durablePath, append(notebookBytes(t, durablePath), []byte("\nOwner annotation\n")...))
	destination := t.TempDir()
	stop := errors.New("interrupted before registry publication")
	_, err := n.Relocate(context.Background(), destination, func(context.Context, string, string) error { return stop })
	if !errors.Is(err, stop) {
		t.Fatalf("relocation interruption: %v", err)
	}
	staging, err := knowledge.OpenNotebook(context.Background(), destination, okfv01.Codec{}, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = staging.Close() })
	return n, source, staging, destination
}

func TestNotebookAbortRelocationUnblocksPrivateSourceWithoutPublishing(t *testing.T) {
	for _, endpoint := range []string{"source", "destination"} {
		t.Run(endpoint, func(t *testing.T) {
			n, source, staging, destination := notebookInterruptedRelocation(t)
			originalDurable := notebookBytes(t, filepath.Join(source, "z.md"))
			unrelated := filepath.Join(destination, "owner.md")
			notebookWriteBytes(t, unrelated, []byte("unrelated owner file"))
			handle := n
			if endpoint == "destination" {
				handle = staging
			}
			sourceManifest := notebookBytes(t, filepath.Join(source, ".prowl-notebook.json"))
			destManifest := notebookBytes(t, filepath.Join(destination, ".prowl-notebook.json"))
			denied := errors.New("registry no longer authorizes abort")
			if err := handle.AbortRelocation(context.Background(), func(context.Context, string, string) error { return denied }); !errors.Is(err, denied) {
				t.Fatalf("abort guard error was not preserved: %v", err)
			}
			if !bytes.Equal(notebookBytes(t, filepath.Join(source, ".prowl-notebook.json")), sourceManifest) ||
				!bytes.Equal(notebookBytes(t, filepath.Join(destination, ".prowl-notebook.json")), destManifest) {
				t.Fatal("denied abort changed a journal")
			}
			ctx, cancel := context.WithCancel(context.Background())
			err := handle.AbortRelocation(ctx, func(context.Context, string, string) error {
				cancel()
				return nil
			})
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("cancelled abort: %v", err)
			}
			if _, err := os.Stat(filepath.Join(destination, "a.md")); err != nil {
				t.Fatalf("cancelled abort removed staging content: %v", err)
			}
			if err := handle.AbortRelocation(context.Background(), func(_ context.Context, old, next string) error {
				if old != source || next != destination {
					return errors.New("wrong source/destination guard binding")
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			for _, path := range []string{"a.md", "z.md"} {
				if _, err := n.Read(context.Background(), path); err != nil {
					t.Fatalf("source remained blocked after abort: %v", err)
				}
				if _, err := os.Stat(filepath.Join(destination, path)); !os.IsNotExist(err) {
					t.Fatalf("private staging copy retained: %s: %v", path, err)
				}
			}
			if !bytes.Equal(notebookBytes(t, filepath.Join(source, "z.md")), originalDurable) ||
				string(notebookBytes(t, unrelated)) != "unrelated owner file" {
				t.Fatal("abort modified source annotations or unrelated destination content")
			}
			if err := n.DeleteAutomatic(context.Background(), []string{"a.md"}); err != nil {
				t.Fatalf("privacy purge remained blocked after abort: %v", err)
			}
			if _, err := n.Read(context.Background(), "z.md"); err != nil {
				t.Fatalf("privacy purge removed durable ownership: %v", err)
			}
			if err := n.AbortRelocation(context.Background(), func(context.Context, string, string) error {
				t.Fatal("completed abort rechecked a nonexistent transfer")
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestNotebookAbortRelocationPreservesEditedStagingAndResumesAbort(t *testing.T) {
	n, source, staging, destination := notebookInterruptedRelocation(t)
	path := filepath.Join(destination, "z.md")
	original := notebookBytes(t, path)
	edited := append(append([]byte(nil), original...), []byte("\nHuman changed staging content\n")...)
	notebookWriteBytes(t, path, edited)
	guard := func(context.Context, string, string) error { return nil }
	if err := n.AbortRelocation(context.Background(), guard); !errors.Is(err, knowledge.ErrNotebookConflict) {
		t.Fatalf("edited staging abort: %v", err)
	}
	if !bytes.Equal(notebookBytes(t, path), edited) {
		t.Fatal("abort overwrote the human staging edit")
	}
	if _, err := os.Stat(filepath.Join(destination, "a.md")); err != nil {
		t.Fatalf("abort deleted a prefix before conflict preflight: %v", err)
	}
	if _, err := n.Relocate(context.Background(), destination, func(context.Context, string, string) error {
		t.Fatal("aborting relocation attempted publication")
		return nil
	}); !errors.Is(err, knowledge.ErrNotebookMoving) {
		t.Fatalf("aborting relocation resumed as a publish: %v", err)
	}
	// Only the owner resolves the conflict; abort never reconstructs annotations.
	notebookWriteBytes(t, path, original)
	if err := staging.AbortRelocation(context.Background(), guard); err != nil {
		t.Fatal(err)
	}
	if _, err := n.Read(context.Background(), "a.md"); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(notebookBytes(t, filepath.Join(source, "z.md")), original) {
		t.Fatal("abort altered original durable human content")
	}
}

func TestNotebookAbortRelocationRefusesCommittedRegistryPointer(t *testing.T) {
	for _, phase := range []string{"copying-after-cas", "published"} {
		t.Run(phase, func(t *testing.T) {
			n, source := notebookFixture(t)
			putNotebook(t, n, "a.md", knowledge.NotebookAutomatic, "canonical content")
			original := notebookBytes(t, filepath.Join(source, "a.md"))
			destination := t.TempDir()
			canonical := source
			stop := errors.New("crash after registry commit")
			_, err := n.Relocate(context.Background(), destination, func(context.Context, string, string) error {
				canonical = destination
				if phase == "copying-after-cas" {
					return stop
				}
				notebookWriteBytes(t, filepath.Join(source, "a.md"), append(append([]byte(nil), original...), []byte("\nOwner cleanup conflict\n")...))
				return nil
			})
			if phase == "copying-after-cas" && !errors.Is(err, stop) {
				t.Fatalf("interrupted CAS: %v", err)
			}
			if phase == "published" && !errors.Is(err, knowledge.ErrNotebookConflict) {
				t.Fatalf("published cleanup interruption: %v", err)
			}
			staging, err := knowledge.OpenNotebook(context.Background(), destination, okfv01.Codec{}, false)
			if err != nil {
				t.Fatal(err)
			}
			defer staging.Close()
			denied := errors.New("registry already points at destination")
			err = staging.AbortRelocation(context.Background(), func(_ context.Context, old, next string) error {
				if canonical != old || canonical == next {
					return denied
				}
				return nil
			})
			if phase == "copying-after-cas" && !errors.Is(err, denied) {
				t.Fatalf("ambiguous copying journal bypassed registry guard: %v", err)
			}
			if phase == "published" && !errors.Is(err, knowledge.ErrNotebookConflict) {
				t.Fatalf("published journal was abortable: %v", err)
			}
			if !bytes.Equal(notebookBytes(t, filepath.Join(destination, "a.md")), original) {
				t.Fatal("abort removed or changed already-published canonical content")
			}
			notebookWriteBytes(t, filepath.Join(source, "a.md"), original)
			recovered, err := staging.RecoverRelocation(context.Background(), func(_ context.Context, _, next string) error {
				if canonical != next {
					return errors.New("recovery must not publish a new registry pointer")
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			defer recovered.Close()
			if _, err := recovered.Read(context.Background(), "a.md"); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestNotebookAbortRelocationCrashRetryFromDestination(t *testing.T) {
	for _, cutpoint := range []string{"partial-stage-cleanup", "stage-tombstone", "before-stage-manifest"} {
		t.Run(cutpoint, func(t *testing.T) {
			n, source, staging, destination := notebookInterruptedRelocation(t)
			for _, root := range []string{source, destination} {
				path := filepath.Join(root, ".prowl-notebook.json")
				var manifest map[string]any
				if err := json.Unmarshal(notebookBytes(t, path), &manifest); err != nil {
					t.Fatal(err)
				}
				manifest["transfer"].(map[string]any)["phase"] = "aborting"
				data, err := json.Marshal(manifest)
				if err != nil {
					t.Fatal(err)
				}
				notebookWriteBytes(t, path, data)
			}
			if err := os.Remove(filepath.Join(destination, "a.md")); err != nil {
				t.Fatal(err)
			}
			if cutpoint != "partial-stage-cleanup" {
				if err := os.Remove(filepath.Join(destination, "z.md")); err != nil {
					t.Fatal(err)
				}
				path := filepath.Join(destination, ".prowl-notebook.json")
				if cutpoint == "before-stage-manifest" {
					if err := os.Remove(path); err != nil {
						t.Fatal(err)
					}
				} else {
					var manifest map[string]any
					if err := json.Unmarshal(notebookBytes(t, path), &manifest); err != nil {
						t.Fatal(err)
					}
					delete(manifest, "transfer")
					manifest["notes"] = map[string]any{}
					manifest["retired"] = source
					data, err := json.Marshal(manifest)
					if err != nil {
						t.Fatal(err)
					}
					notebookWriteBytes(t, path, data)
				}
			}
			handle := staging
			if cutpoint == "before-stage-manifest" {
				handle = n // No notebook was yet claimed at the destination.
			}
			if err := handle.AbortRelocation(context.Background(), func(_ context.Context, old, next string) error {
				if old != source || next != destination {
					return errors.New("wrong abort binding")
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := n.Read(context.Background(), "a.md"); err != nil {
				t.Fatalf("source remained blocked after abort recovery: %v", err)
			}
			if err := n.DeleteAutomatic(context.Background(), []string{"a.md"}); err != nil {
				t.Fatal(err)
			}
			for _, path := range []string{"a.md", "z.md"} {
				if _, err := os.Stat(filepath.Join(destination, path)); !os.IsNotExist(err) {
					t.Fatalf("staging content stranded after abort recovery: %s: %v", path, err)
				}
			}
		})
	}
}

func TestNotebookEntriesListsMetadataWithoutReadingOrRecoveringBodies(t *testing.T) {
	n, root := notebookFixture(t)
	ctx := context.Background()
	putNotebook(t, n, "z.md", knowledge.NotebookAutomatic, "automatic observation")
	putNotebook(t, n, "a.md", knowledge.NotebookDurable, "durable generated")
	notebookWriteBytes(t, filepath.Join(root, "unowned.md"), []byte("unowned invalid Markdown"))
	// Metadata enumeration must still work when selected canonical reads would
	// reject an oversized file or replacement symlink. It never reads either.
	oversized := bytes.Repeat([]byte("x"), int(knowledge.MaxDocumentBytes)+1)
	notebookWriteBytes(t, filepath.Join(root, "a.md"), oversized)
	outside := filepath.Join(t.TempDir(), "owner.md")
	notebookWriteBytes(t, outside, []byte("outside owner content"))
	if err := os.Remove(filepath.Join(root, "z.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "z.md")); err != nil {
		t.Fatal(err)
	}
	assertEntries := func() {
		t.Helper()
		entries, err := n.Entries(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 2 ||
			entries[0] != (knowledge.NotebookEntryInfo{Path: "a.md", Kind: knowledge.NotebookDurable, ID: "a.md"}) ||
			entries[1] != (knowledge.NotebookEntryInfo{Path: "z.md", Kind: knowledge.NotebookAutomatic, ID: "z.md"}) {
			t.Fatalf("wrong owned metadata/order: %+v", entries)
		}
	}
	assertEntries()
	for _, path := range []string{"a.md", "z.md"} {
		if _, err := n.Read(ctx, path); err == nil {
			t.Fatalf("metadata enumeration replaced canonical validation for %s", path)
		}
	}
	manifestPath := filepath.Join(root, ".prowl-notebook.json")
	var manifest map[string]any
	if err := json.Unmarshal(notebookBytes(t, manifestPath), &manifest); err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256([]byte("prior canonical bytes"))
	manifest["pending"] = map[string]any{
		"path": "a.md", "before": hex.EncodeToString(digest[:]), "after": "",
	}
	data, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	notebookWriteBytes(t, manifestPath, data)
	// Recovering this pending mutation would attempt an oversized body read.
	// Entries must leave that reconciliation to an explicit canonical operation.
	assertEntries()
	if !bytes.Equal(notebookBytes(t, manifestPath), data) {
		t.Fatal("metadata enumeration mutated the pending journal")
	}
	if string(notebookBytes(t, outside)) != "outside owner content" {
		t.Fatal("metadata enumeration touched a replacement symlink target")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := n.Entries(cancelled); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled metadata enumeration: %v", err)
	}
}

func TestNotebookEntriesHonorsRelocationState(t *testing.T) {
	n, _, staging, _ := notebookInterruptedRelocation(t)
	for _, handle := range []*knowledge.Notebook{n, staging} {
		if _, err := handle.Entries(context.Background()); !errors.Is(err, knowledge.ErrNotebookMoving) {
			t.Fatalf("enumerated a pending relocation endpoint: %v", err)
		}
	}
	if err := n.AbortRelocation(context.Background(), func(context.Context, string, string) error { return nil }); err != nil {
		t.Fatal(err)
	}
	entries, err := n.Entries(context.Background())
	if err != nil || len(entries) != 2 {
		t.Fatalf("active source metadata after abort: %+v, %v", entries, err)
	}
	if _, err := staging.Entries(context.Background()); !errors.Is(err, knowledge.ErrNotebookRetired) {
		t.Fatalf("enumerated a retired destination: %v", err)
	}
}

func TestNotebookReadSnapshotAutomaticRejectsHumanEditsWithoutChangingRead(t *testing.T) {
	n, root := notebookFixture(t)
	ctx := context.Background()
	putNotebook(t, n, "automatic.md", knowledge.NotebookAutomatic, "owned observation")
	path := filepath.Join(root, "automatic.md")
	original := notebookBytes(t, path)
	doc, snapshot, err := n.ReadSnapshot(ctx, "automatic.md")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(snapshot, original) || !bytes.Contains(doc.Body, []byte("owned observation")) {
		t.Fatal("strict snapshot did not return exact canonical content")
	}
	edited := append(append([]byte(nil), original...), []byte("\nHuman automatic annotation\n")...)
	notebookWriteBytes(t, path, edited)
	doc, snapshot, err = n.ReadSnapshot(ctx, "automatic.md")
	if !errors.Is(err, knowledge.ErrNotebookConflict) || doc != nil || snapshot != nil {
		t.Fatalf("edited automatic snapshot exposed unvalidated content: %+v, %q, %v", doc, snapshot, err)
	}
	read, err := n.Read(ctx, "automatic.md")
	if err != nil || !bytes.Contains(read.Body, []byte("Human automatic annotation")) {
		t.Fatalf("ordinary Read no longer exposes preserved human content: %+v, %v", read, err)
	}
	if !bytes.Equal(notebookBytes(t, path), edited) {
		t.Fatal("strict snapshot overwrote a human edit")
	}
}

func TestNotebookReadSnapshotDurablePreservesHumanBytesAndRejectsOwnedEdits(t *testing.T) {
	n, root := notebookFixture(t)
	ctx := context.Background()
	putNotebook(t, n, "durable.md", knowledge.NotebookDurable, "owned generated paragraph")
	path := filepath.Join(root, "durable.md")
	original := notebookBytes(t, path)
	human := bytes.Replace(original, []byte("---\n"), []byte("---\n# human YAML comment\ncustom: 'exact owner quotes'\n"), 1)
	human = bytes.Replace(human, []byte("title: Notebook test"), []byte("title: Owner title"), 1)
	human = bytes.Replace(human, []byte("<!-- prowl:note:start -->"), []byte("Human introduction\n\n<!-- prowl:note:start -->"), 1)
	human = append(human, []byte("\nHuman trailing annotations\n")...)
	notebookWriteBytes(t, path, human)
	doc, snapshot, err := n.ReadSnapshot(ctx, "durable.md")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(snapshot, human) || doc.Title != "Owner title" ||
		!bytes.Contains(doc.Body, []byte("Human introduction")) ||
		!bytes.Contains(doc.Body, []byte("Human trailing annotations")) {
		t.Fatalf("durable snapshot changed or excluded human content: %+v, %q", doc, snapshot)
	}
	for _, edit := range []string{"generated-paragraph", "missing-marker", "duplicate-marker"} {
		t.Run(edit, func(t *testing.T) {
			var changed []byte
			switch edit {
			case "generated-paragraph":
				changed = bytes.Replace(human, []byte("owned generated paragraph"), []byte("human correction inside owned block"), 1)
			case "missing-marker":
				changed = bytes.Replace(human, []byte("<!-- prowl:note:end -->"), nil, 1)
			case "duplicate-marker":
				changed = append(append([]byte(nil), human...), []byte("\n<!-- prowl:note:start -->\n")...)
			}
			notebookWriteBytes(t, path, changed)
			doc, snapshot, err := n.ReadSnapshot(ctx, "durable.md")
			if !errors.Is(err, knowledge.ErrNotebookConflict) || doc != nil || snapshot != nil {
				t.Fatalf("owned durable edit accepted as a strict snapshot: %+v, %q, %v", doc, snapshot, err)
			}
			if _, err := n.Read(ctx, "durable.md"); err != nil {
				t.Fatalf("ordinary Read rejected preserved durable content: %v", err)
			}
			if !bytes.Equal(notebookBytes(t, path), changed) {
				t.Fatal("strict snapshot changed conflicting durable content")
			}
		})
	}
}

func TestNotebookReadSnapshotAutomaticMalformedEditIsOwnershipConflict(t *testing.T) {
	n, root := notebookFixture(t)
	putNotebook(t, n, "a.md", knowledge.NotebookAutomatic, "owned generated content")
	path := filepath.Join(root, "a.md")
	original := notebookBytes(t, path)
	malformed := bytes.Replace(original, []byte("type: Playbook"), []byte("type: [unterminated"), 1)
	notebookWriteBytes(t, path, malformed)
	doc, data, err := n.ReadSnapshot(context.Background(), "a.md")
	if !errors.Is(err, knowledge.ErrNotebookConflict) || doc != nil || data != nil {
		t.Fatalf("malformed automatic edit bypassed full-file ownership conflict: %+v, %q, %v", doc, data, err)
	}
	if !bytes.Equal(notebookBytes(t, path), malformed) {
		t.Fatal("malformed human edit was rewritten")
	}
}
