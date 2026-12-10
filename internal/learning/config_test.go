package learning

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestSharedConfigDefaultsAndOptOutWithoutLegacyState(t *testing.T) {
	t.Setenv("PROWL_LEARNING", "")
	path := filepath.Join(t.TempDir(), "not-created", "learning.toml")
	config, err := LoadConfigContext(context.Background(), path)
	if err != nil || config != DefaultConfig() {
		t.Fatalf("missing settings: %+v %v", config, err)
	}
	if _, err := os.Stat(filepath.Dir(path)); !os.IsNotExist(err) {
		t.Fatalf("loading defaults created state: %v", err)
	}
	for _, value := range []string{"off", "0", "false"} {
		t.Setenv("PROWL_LEARNING", value)
		config, err := LoadConfigContext(context.Background(), path)
		if err != nil || config.Enabled {
			t.Fatalf("opt-out %q bypassed: %+v %v", value, config, err)
		}
	}
}

func TestSharedConfigPreservesConfiguredLimitsAndRejectsMalformed(t *testing.T) {
	t.Setenv("PROWL_LEARNING", "")
	path := filepath.Join(t.TempDir(), "learning.toml")
	if err := os.WriteFile(path, []byte("enabled = false\nmax_records = 3\nretention_days = 4\nquery_threshold = 5\n"), 0600); err != nil {
		t.Fatal(err)
	}
	config, err := LoadConfigContext(context.Background(), path)
	if err != nil || config.Enabled || config.MaxRecords != 3 || config.RetentionDays != 4 || config.QueryThreshold != 5 {
		t.Fatalf("configured policy lost: %+v %v", config, err)
	}
	for _, content := range []string{"enabled = [", "unknown_setting = true", "max_records = 0", "retention_days = -1", "query_threshold = 1"} {
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadConfigContext(context.Background(), path); err == nil {
			t.Fatalf("invalid settings accepted: %s", content)
		}
	}
}

func TestStableScopeLegacyAliasKeepsOriginalRecordIdentity(t *testing.T) {
	engine, _ := fixtureEngine(t)
	ctx := context.Background()
	old, err := engine.Ingest(ctx, Event{Kind: "lesson", Topic: "build preparation", Summary: "Initial prerequisites"})
	if err != nil {
		t.Fatal(err)
	}
	options := engine.options
	options.Scope = StableScope("project", "worktree")
	options.LegacyScopes = []string{engine.scope}
	managed, err := New(options)
	if err != nil {
		t.Fatal(err)
	}
	updated, err := managed.Ingest(ctx, Event{Kind: "lesson", Topic: "build preparation", Summary: "Corrected prerequisites"})
	if err != nil || updated.Action != "updated" || updated.ID != old.ID {
		t.Fatalf("stable cutover forked legacy recipe: %+v %v", updated, err)
	}
	records, err := managed.Recall(ctx, RecallRequest{Query: "prerequisites"})
	if err != nil || len(records) != 1 || records[0].Scope != options.Scope || records[0].Observations != 2 {
		t.Fatalf("legacy transition lost ownership/history: %+v %v", records, err)
	}
	foreignOptions := options
	foreignOptions.Scope, foreignOptions.LegacyScopes = StableScope("other", "worktree"), nil
	foreign, err := New(foreignOptions)
	if err != nil {
		t.Fatal(err)
	}
	records, err = foreign.Recall(ctx, RecallRequest{})
	if err != nil || len(records) != 0 {
		t.Fatalf("alias selected another owner: %+v %v", records, err)
	}
}
