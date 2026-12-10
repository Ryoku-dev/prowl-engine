package learning

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestFeedbackKeepsHandoffPrivateAndDoesNotReviveRetiredNavigation(t *testing.T) {
	engine, _ := fixtureEngine(t)
	ctx := context.Background()
	handoff, err := engine.Ingest(ctx, Event{Kind: "handoff", Session: "task-a", Topic: "handoff", Summary: "Private pending task"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Ingest(ctx, Event{Kind: "feedback", Target: handoff.ID, Rating: "helpful"}); err != nil {
		t.Fatal(err)
	}
	foreign, err := engine.Handoff(ctx, HandoffRequest{Session: "task-b"})
	if err != nil {
		t.Fatal(err)
	}
	if len(foreign) != 0 {
		t.Fatalf("feedback leaked a task handoff: %+v", foreign)
	}
	own, err := engine.Handoff(ctx, HandoffRequest{Session: "task-a"})
	if err != nil {
		t.Fatal(err)
	}
	if len(own) != 1 || own[0].Helpful != 1 || own[0].Kind != "handoff" {
		t.Fatalf("feedback lost handoff state: %+v", own)
	}
	var navigation Result
	for _, session := range []string{"one", "two"} {
		navigation, err = engine.ObserveQuery(ctx, session, "cache source", []Evidence{{Path: "cache.go", Symbol: "CachePolicy"}})
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, err := engine.Ingest(ctx, Event{Kind: "feedback", Target: navigation.ID, Rating: "wrong"}); err != nil {
		t.Fatal(err)
	}
	retired, err := engine.ObserveQuery(ctx, "three", "cache source", []Evidence{{Path: "cache.go", Symbol: "CachePolicy"}})
	if err != nil {
		t.Fatal(err)
	}
	if retired.Action != "ignored" {
		t.Fatalf("automatic lookup overrode negative feedback: %+v", retired)
	}
}

func TestLearningReclaimsExpiredSlotsWithoutManualMaintenance(t *testing.T) {
	engine, now := fixtureEngine(t)
	engine.config.MaxRecords = 1
	ctx := context.Background()
	old, err := engine.Ingest(ctx, Event{Kind: "lesson", Topic: "old", Summary: "Old observation"})
	if err != nil {
		t.Fatal(err)
	}
	*now = now.Add(91 * 24 * time.Hour)
	newer, err := engine.Ingest(ctx, Event{Kind: "lesson", Topic: "new", Summary: "Current observation"})
	if err != nil {
		t.Fatal(err)
	}
	if newer.Action != "created" {
		t.Fatalf("expired record blocked self-maintenance: %+v", newer)
	}
	if _, err := os.Stat(filepath.Join(engine.options.KnowledgeRoot, old.Path)); !os.IsNotExist(err) {
		t.Fatalf("expired record not reclaimed: %v", err)
	}
}

func TestLearningNeverOverwritesAcceptedDocumentAtAutomaticPath(t *testing.T) {
	engine, _ := fixtureEngine(t)
	ctx := context.Background()
	topic := "reserved topic"
	id := engine.id(topic)
	path := filepath.Join(engine.options.KnowledgeRoot, "learned", id+".md")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	accepted := []byte("---\ntype: Decision\ntitle: Human-owned decision\nprowl:\n  id: human-owned\n---\nPreserve this policy.\n")
	if err := os.WriteFile(path, accepted, 0600); err != nil {
		t.Fatal(err)
	}
	result, err := engine.Ingest(ctx, Event{Kind: "lesson", Topic: topic, Summary: "Do not replace accepted policy"})
	if err != nil {
		t.Fatal(err)
	}
	if result.Action != "rejected" {
		t.Fatalf("unsafe ownership assumption: %+v", result)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != string(accepted) {
		t.Fatal("accepted document changed")
	}
}
