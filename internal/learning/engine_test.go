package learning

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/neur0map/prowl/internal/workspace"
)

func fixtureEngine(t *testing.T) (*Engine, *time.Time) {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "cache.go"), []byte("package cache\nfunc CachePolicy() string { return \"bounded\" }\n"), 0600); err != nil {
		t.Fatal(err)
	}
	ws, err := workspace.Create(root)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	engine, err := New(Options{SourceRoot: root, KnowledgeRoot: ws.Knowledge, DatabasePath: ws.DB, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	return engine, &now
}

func TestAutomaticCorrectionDeduplicatesWithoutClaimingVerification(t *testing.T) {
	engine, _ := fixtureEngine(t)
	ctx := context.Background()
	event := Event{Version: 1, Kind: "correction", Origin: "user", Topic: "build prerequisites", Summary: "Build with the sqlite_fts5 tag before judging search failures."}
	first, err := engine.Ingest(ctx, event)
	if err != nil {
		t.Fatal(err)
	}
	second, err := engine.Ingest(ctx, event)
	if err != nil {
		t.Fatal(err)
	}
	if first.Action != "created" || first.Status != "provisional" || first.Trust != "user-reported" || second.Action != "duplicate" {
		t.Fatalf("first=%+v second=%+v", first, second)
	}
	records, err := engine.Recall(ctx, RecallRequest{Query: "sqlite"})
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 || !strings.Contains(records[0].Content, "sqlite_fts5") || records[0].Observations != 1 {
		t.Fatalf("records=%+v", records)
	}
}

func TestFailureThenSuccessRecordsSequenceNotInventedCause(t *testing.T) {
	engine, _ := fixtureEngine(t)
	ctx := context.Background()
	_, err := engine.Ingest(ctx, Event{Kind: "tool_result", Command: "go test -tags sqlite_fts5 ./internal/query", Summary: "Missing generated fixture", Outcome: "failure", ExitCode: 1})
	if err != nil {
		t.Fatal(err)
	}
	result, err := engine.Ingest(ctx, Event{Kind: "tool_result", Command: "go test -tags sqlite_fts5 ./internal/query", Summary: "Tests pass after fixture was restored", Outcome: "success"})
	if err != nil {
		t.Fatal(err)
	}
	records, err := engine.Recall(ctx, RecallRequest{Query: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 || !strings.Contains(records[0].Content, "Missing generated fixture") || !strings.Contains(records[0].Content, "causality is not inferred") || result.Status == "verified" {
		t.Fatalf("result=%+v records=%+v", result, records)
	}
}

func TestRepeatedEvidenceNavigationBecomesUsefulAndTurnsStale(t *testing.T) {
	engine, _ := fixtureEngine(t)
	ctx := context.Background()
	for _, session := range []string{"one", "two"} {
		_, err := engine.ObserveQuery(ctx, session, "bounded cache policy", []Evidence{{Path: "cache.go", Symbol: "CachePolicy"}})
		if err != nil {
			t.Fatal(err)
		}
	}
	records, err := engine.Recall(ctx, RecallRequest{Query: "cache"})
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 || records[0].Status != "verified" || records[0].Freshness != "current" {
		t.Fatalf("records=%+v", records)
	}
	if err := os.WriteFile(filepath.Join(engine.options.SourceRoot, "cache.go"), []byte("package cache\nfunc CachePolicy() string { return \"unbounded\" }\n"), 0600); err != nil {
		t.Fatal(err)
	}
	records, err = engine.Recall(ctx, RecallRequest{Query: "cache"})
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 0 {
		t.Fatalf("stale recipe returned: %+v", records)
	}
	records, err = engine.Recall(ctx, RecallRequest{Query: "cache", IncludeStale: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 || records[0].Freshness != "stale" {
		t.Fatalf("records=%+v", records)
	}
}

func TestLearningScopeSecretsSupersessionAndPurge(t *testing.T) {
	engine, _ := fixtureEngine(t)
	ctx := context.Background()
	foreign, err := engine.Ingest(ctx, Event{Kind: "lesson", Project: t.TempDir(), Summary: "Foreign lesson"})
	if err != nil {
		t.Fatal(err)
	}
	if foreign.Action != "rejected" {
		t.Fatalf("foreign=%+v", foreign)
	}
	secret := "ghp_" + strings.Repeat("A", 36)
	rejected, err := engine.Ingest(ctx, Event{Kind: "lesson", Summary: "Use " + secret})
	if err != nil {
		t.Fatal(err)
	}
	if rejected.Action != "rejected" {
		t.Fatalf("secret=%+v", rejected)
	}
	old, err := engine.Ingest(ctx, Event{Kind: "lesson", Topic: "old build", Summary: "Use the old command"})
	if err != nil {
		t.Fatal(err)
	}
	newer, err := engine.Ingest(ctx, Event{Kind: "correction", Origin: "user", Topic: "new build", Summary: "Use the new command", Supersedes: old.ID})
	if err != nil {
		t.Fatal(err)
	}
	records, err := engine.Recall(ctx, RecallRequest{Query: "command"})
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 || records[0].ID != newer.ID {
		t.Fatalf("records=%+v", records)
	}
	results, err := engine.Forget(ctx, ForgetRequest{IDs: []string{newer.ID}, Purge: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 1 {
		t.Fatalf("purge=%+v", results)
	}
	if _, err := os.Stat(filepath.Join(engine.options.KnowledgeRoot, newer.Path)); !os.IsNotExist(err) {
		t.Fatalf("record retained after purge: %v", err)
	}
	var leaked bool
	filepath.WalkDir(engine.options.KnowledgeRoot, func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			raw, _ := os.ReadFile(path)
			leaked = leaked || strings.Contains(string(raw), secret)
		}
		return err
	})
	if leaked {
		t.Fatal("rejected secret persisted")
	}
}

func TestLearningExpiryAndDisabledMode(t *testing.T) {
	engine, now := fixtureEngine(t)
	ctx := context.Background()
	_, err := engine.Ingest(ctx, Event{Kind: "handoff", Session: "task-a", Summary: "Pending cache investigation"})
	if err != nil {
		t.Fatal(err)
	}
	*now = now.Add(8 * 24 * time.Hour)
	records, err := engine.Handoff(ctx, HandoffRequest{Session: "task-a"})
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 0 {
		t.Fatalf("expired handoff=%+v", records)
	}
	results, err := engine.Consolidate(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 1 || results[0].Action != "forgotten" {
		t.Fatalf("prune=%+v", results)
	}
	engine.config.Enabled = false
	result, err := engine.Ingest(ctx, Event{Kind: "lesson", Summary: "Do not retain"})
	if err != nil {
		t.Fatal(err)
	}
	if result.Action != "disabled" {
		t.Fatalf("disabled=%+v", result)
	}
	status, err := engine.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if status.Records != 0 {
		t.Fatalf("disabled mode wrote records: %+v", status)
	}
}

func TestEvidenceCannotEscapeRootOrForgeCurrentHash(t *testing.T) {
	engine, _ := fixtureEngine(t)
	ctx := context.Background()
	rejected, err := engine.Ingest(ctx, Event{Kind: "query", Query: "outside", Evidence: []Evidence{{Path: "../outside.go"}}})
	if err != nil {
		t.Fatal(err)
	}
	if rejected.Action != "rejected" {
		t.Fatalf("escape=%+v", rejected)
	}
	for _, session := range []string{"one", "two"} {
		result, err := engine.ObserveQuery(ctx, session, "cache", []Evidence{{Path: "cache.go", Symbol: "CachePolicy", ContentHash: "sha256:" + strings.Repeat("0", 64)}})
		if err != nil {
			t.Fatal(err)
		}
		if result.Status == "verified" {
			t.Fatalf("forged hash became verified: %+v", result)
		}
	}
}
