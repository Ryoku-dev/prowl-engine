package artifact

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/neur0map/prowl/internal/store"
)

func fixture(t *testing.T) (*Engine, *time.Time) {
	t.Helper()
	root := t.TempDir()
	database, err := store.Open(filepath.Join(root, "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	now := time.Now()
	return &Engine{Store: database, Root: root, Now: func() time.Time { return now }}, &now
}

func TestOutputWindowsRecoverExactRetainedText(t *testing.T) {
	engine, _ := fixture(t)
	ctx := context.Background()
	text := strings.Repeat("A🌱γ line\n", 500)
	first, err := engine.Ingest(ctx, "compiler log", strings.NewReader(text))
	if err != nil {
		t.Fatal(err)
	}
	if first.Complete || first.Recovery == "" {
		t.Fatalf("missing continuation: %+v", first)
	}
	var recovered strings.Builder
	offset := 0
	for {
		view, err := engine.Get(ctx, first.Artifact.ID, offset, 13)
		if err != nil {
			t.Fatal(err)
		}
		recovered.WriteString(view.Text)
		if view.Complete {
			break
		}
		if view.NextOffset <= offset {
			t.Fatal("continuation did not advance")
		}
		offset = view.NextOffset
	}
	if recovered.String() != text {
		t.Fatal("recoverable output lost or duplicated bytes")
	}
	if _, err := engine.Get(ctx, first.Artifact.ID, 2, 100); err == nil {
		t.Fatal("accepted a UTF-8 continuation-byte offset")
	}
}

func TestOutputSearchIsScopedAndSecretsAreNotRetained(t *testing.T) {
	engine, _ := fixture(t)
	ctx := context.Background()
	secret := "ghp_" + strings.Repeat("Ab3dE9", 6)
	view, err := engine.Ingest(ctx, "compiler log", strings.NewReader("linker failure: undefined exported symbol\ncredential="+secret))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(view.Text, secret) || view.Artifact.Redactions == 0 || !strings.Contains(view.Fidelity, "redacted") {
		t.Fatalf("unsafe preview: %+v", view)
	}
	matches, err := engine.Search(ctx, "undefined symbol", 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 1 || matches[0].Artifact.ID != view.Artifact.ID {
		t.Fatalf("search=%+v", matches)
	}
	foreign := *engine
	foreign.Root = t.TempDir()
	if _, err := foreign.Get(ctx, view.Artifact.ID, 0, 100); err == nil {
		t.Fatal("foreign project handle accepted")
	}
	matches, err = foreign.Search(ctx, "undefined symbol", 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 0 {
		t.Fatalf("cross-project search leak: %+v", matches)
	}
}

func TestOutputRetentionExpiryAndExplicitPurge(t *testing.T) {
	engine, now := fixture(t)
	ctx := context.Background()
	engine.MaxItems = 1
	first, err := engine.Ingest(ctx, "one", strings.NewReader("first failure"))
	if err != nil {
		t.Fatal(err)
	}
	*now = now.Add(time.Second)
	second, err := engine.Ingest(ctx, "two", strings.NewReader("second failure"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Get(ctx, first.Artifact.ID, 0, 100); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("old output not evicted: %v", err)
	}
	*now = now.Add(8 * 24 * time.Hour)
	if _, err := engine.Get(ctx, second.Artifact.ID, 0, 100); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expired output visible: %v", err)
	}
	count, err := engine.Prune(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("expired prune=%d", count)
	}
	third, err := engine.Ingest(ctx, "three", strings.NewReader("private marker to erase"))
	if err != nil {
		t.Fatal(err)
	}
	count, err = engine.Prune(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("all prune=%d", count)
	}
	if _, err := engine.Get(ctx, third.Artifact.ID, 0, 100); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("purged output returned: %v", err)
	}
}

func TestOutputRejectsOversizedAndBinaryInput(t *testing.T) {
	engine, _ := fixture(t)
	ctx := context.Background()
	if _, err := engine.Ingest(ctx, "binary", strings.NewReader(string([]byte{0xff, 0xfe}))); err == nil {
		t.Fatal("invalid UTF-8 retained")
	}
	if _, err := engine.Ingest(ctx, "oversized", strings.NewReader(strings.Repeat("x", MaxInputBytes+1))); err == nil {
		t.Fatal("oversized output silently truncated")
	}
	view, err := engine.Ingest(ctx, "valid", strings.NewReader("okay"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Get(ctx, view.Artifact.ID, 0, -1); err == nil {
		t.Fatal("negative window accepted")
	}
}
