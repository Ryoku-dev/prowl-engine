package query

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/neur0map/prowl/internal/index"
	"github.com/neur0map/prowl/internal/store"
)

func TestDefinitionReturnsSymbolBody(t *testing.T) {
	dir := t.TempDir()
	src := "package widget\n\n// Battery renders the charge level.\nfunc Battery() string {\n\treturn \"charge\"\n}\n\nfunc Other() {}\n"
	if err := os.WriteFile(filepath.Join(dir, "battery.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module w\n\ngo 1.25\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := store.Open(filepath.Join(t.TempDir(), "i.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := index.Index(s, dir, nil); err != nil {
		t.Fatal(err)
	}
	q := New(s)

	def, err := q.Definition(dir, "Battery")
	if err != nil {
		t.Fatal(err)
	}
	if def.Name != "Battery" || def.File != "battery.go" {
		t.Fatalf("def = %+v, want Battery in battery.go", def)
	}
	if !strings.Contains(def.Code, "func Battery() string") || !strings.Contains(def.Code, `return "charge"`) {
		t.Fatalf("code missing the symbol body: %q", def.Code)
	}
	if strings.Contains(def.Code, "func Other") {
		t.Fatalf("code leaked a neighboring symbol: %q", def.Code)
	}

	hits, err := q.FindSymbol("Battery")
	if err != nil || len(hits) == 0 {
		t.Fatalf("find Battery = %v, %v", hits, err)
	}
	byID, err := q.Definition(dir, strconv.FormatInt(hits[0].ID, 10))
	if err != nil {
		t.Fatal(err)
	}
	if byID.Name != "Battery" || byID.File != "battery.go" {
		t.Fatalf("by-id def = %+v", byID)
	}

	if _, err := q.Definition(dir, "NoSuchSymbol"); err == nil {
		t.Fatal("expected an error for an unknown symbol")
	}
}

func TestDefinitionRejectsRangePastChangedFile(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "file.go")
	if err := os.WriteFile(file, []byte("package p\n\n\nfunc Target() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := store.Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := index.Index(s, dir, nil); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("package p\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := New(s).Definition(dir, "Target"); err == nil {
		t.Fatal("expected stale-range error")
	}
	spans, err := New(s).Span(dir, "Target")
	if err != nil || len(spans) != 0 {
		t.Fatalf("stale span = %+v, %v", spans, err)
	}
}

func TestDefinitionRejectsShiftedSymbolBeforeRefresh(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "file.go")
	if err := os.WriteFile(file, []byte("package p\nfunc Target() {}\nfunc Other() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := store.Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := index.Index(s, dir, nil); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("package p\nfunc Other() {}\nfunc Target() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := New(s).Definition(dir, "Target"); err == nil {
		t.Fatal("expected changed-file error instead of another symbol")
	}
	spans, err := New(s).Span(dir, "Target")
	if err != nil || len(spans) != 0 {
		t.Fatalf("changed-file spans = %+v, %v", spans, err)
	}
}

func TestDefinitionQMLComponentReturnsWholeFile(t *testing.T) {
	dir := t.TempDir()
	qml := "import QtQuick\nItem {\n  property int spacing: 8\n  width: 100\n}\n"
	if err := os.WriteFile(filepath.Join(dir, "Panel.qml"), []byte(qml), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := store.Open(filepath.Join(t.TempDir(), "i.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := index.Index(s, dir, nil); err != nil {
		t.Fatal(err)
	}
	def, err := New(s).Definition(dir, "Panel")
	if err != nil {
		t.Fatal(err)
	}
	if def.Kind != "component" {
		t.Fatalf("kind=%q, want component", def.Kind)
	}
	if !strings.Contains(def.Code, "property int spacing") || !strings.Contains(def.Code, "width: 100") {
		t.Fatalf("QML component body should be the whole file, got: %q", def.Code)
	}
	if def.LineEnd < 4 {
		t.Fatalf("line_end=%d, want the whole file", def.LineEnd)
	}
}

func TestDefinitionIncludesDocComment(t *testing.T) {
	dir := t.TempDir()
	src := "package widget\n\n// Battery reports the charge level.\n// Second doc line.\nfunc Battery() int {\n\treturn 1\n}\n\nfunc Plain() {}\n"
	if err := os.WriteFile(filepath.Join(dir, "w.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module w\n\ngo 1.25\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := store.Open(filepath.Join(t.TempDir(), "i.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := index.Index(s, dir, nil); err != nil {
		t.Fatal(err)
	}
	q := New(s)

	def, err := q.Definition(dir, "Battery")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(def.Code, "Battery reports the charge level") || !strings.Contains(def.Code, "Second doc line") {
		t.Fatalf("doc comment not included above the symbol: %q", def.Code)
	}
	if def.LineStart != 3 {
		t.Fatalf("line_start=%d, want 3 (the first doc line)", def.LineStart)
	}

	// A symbol with a blank line above it must not absorb unrelated lines.
	plain, err := q.Definition(dir, "Plain")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(plain.Code, "doc line") || strings.Contains(plain.Code, "func Battery") {
		t.Fatalf("Plain over-reached into earlier lines: %q", plain.Code)
	}
}

func TestAgentsDefinitionAndSpanVerifyCanonicalSource(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "AGENTS.md")
	source := "<!-- prowl-agent -->\ngenerated content\n<!-- /prowl-agent -->\n\n## HumanRule\nFollow it.\n"
	if err := os.WriteFile(path, []byte(source), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := store.Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := index.Index(s, dir, nil); err != nil {
		t.Fatal(err)
	}
	q := New(s)
	check := func() {
		t.Helper()
		def, err := q.Definition(dir, "HumanRule")
		if err != nil {
			t.Fatal(err)
		}
		if def.LineStart != 5 || !strings.HasPrefix(def.Code, "## HumanRule") {
			t.Fatalf("wrong definition: %+v", def)
		}
		spans, err := q.Span(dir, "HumanRule")
		if err != nil || len(spans) != 1 || spans[0].LineStart != 5 {
			t.Fatalf("wrong spans: %+v, %v", spans, err)
		}
	}
	check()
	generatedEdit := strings.Replace(source, "generated content", "alternative words", 1)
	if err := os.WriteFile(path, []byte(generatedEdit), 0o644); err != nil {
		t.Fatal(err)
	}
	check()
	shifted := strings.Replace(generatedEdit, "alternative words", "alternative words\nextra line", 1)
	if err := os.WriteFile(path, []byte(shifted), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := q.Definition(dir, "HumanRule"); err == nil || !strings.Contains(err.Error(), "changed") {
		t.Fatalf("expected shifted definition error, got %v", err)
	}
	if spans, err := q.Span(dir, "HumanRule"); err != nil || len(spans) != 0 {
		t.Fatalf("expected no shifted spans, got %+v, %v", spans, err)
	}
	if _, err := index.Index(s, dir, nil); err != nil {
		t.Fatal(err)
	}
	def, err := q.Definition(dir, "HumanRule")
	if err != nil || def.LineStart != 6 || !strings.HasPrefix(def.Code, "## HumanRule") {
		t.Fatalf("reindexed definition: %+v, %v", def, err)
	}
	if err := os.WriteFile(path, []byte(generatedEdit), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := index.Index(s, dir, nil); err != nil {
		t.Fatal(err)
	}
	stale := strings.Replace(generatedEdit, "Follow it.", "Changed it", 1)
	if err := os.WriteFile(path, []byte(stale), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := q.Definition(dir, "HumanRule"); err == nil || !strings.Contains(err.Error(), "changed") {
		t.Fatalf("expected stale definition error, got %v", err)
	}
	spans, err := q.Span(dir, "HumanRule")
	if err != nil || len(spans) != 0 {
		t.Fatalf("expected no stale spans, got %+v, %v", spans, err)
	}
}

func TestDefinitionPrefersExactNameOverCodeSubstring(t *testing.T) {
	dir := t.TempDir()
	for name, src := range map[string]string{"config.json": "{\"CacheLimit\": 73}\n", "app.go": "package app\nfunc CacheLimitHandler() {}\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0644); err != nil {
			t.Fatal(err)
		}
	}
	s, err := store.Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := index.Index(s, dir, nil); err != nil {
		t.Fatal(err)
	}
	def, err := New(s).Definition(dir, "CacheLimit")
	if err != nil {
		t.Fatal(err)
	}
	if def.Name != "CacheLimit" || def.File != "config.json" {
		t.Fatalf("definition = %+v, want exact config key", def)
	}
}

func TestDefinitionRanksExactDuplicatesBeyondSearchLimit(t *testing.T) {
	dir := t.TempDir()
	for i := 0; i < 51; i++ {
		name := fmt.Sprintf("config%02d.json", i)
		if err := os.WriteFile(filepath.Join(dir, name), []byte("{\"CacheLimit\": 73}\n"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "zzz.go"), []byte("package app\nfunc CacheLimit() {}\n"), 0644); err != nil {
		t.Fatal(err)
	}
	s, err := store.Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := index.Index(s, dir, nil); err != nil {
		t.Fatal(err)
	}
	def, err := New(s).Definition(dir, "CacheLimit")
	if err != nil {
		t.Fatal(err)
	}
	if def.File != "zzz.go" {
		t.Fatalf("definition = %+v, want highest-ranked exact definition", def)
	}
}

func TestDefinitionRejectsOutsideSymlinkWithMatchingContent(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "file.go")
	contents := []byte("package p\nfunc Target() {}\n")
	if err := os.WriteFile(source, contents, 0600); err != nil {
		t.Fatal(err)
	}
	s, err := store.Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := index.Index(s, root, nil); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "outside.go")
	if err := os.WriteFile(outside, contents, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(source); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, source); err != nil {
		t.Fatal(err)
	}
	if _, err := New(s).Definition(root, "Target"); err == nil {
		t.Fatal("definition followed an outside symlink")
	}
}

func TestDefinitionRejectsRetargetedProjectRoot(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "project")
	other := filepath.Join(base, "other")
	for _, dir := range []string{root, other} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "file.go"), []byte("package p\nfunc Target() {}\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	info, err := os.Stat(root)
	if err != nil {
		t.Fatal(err)
	}
	s, err := store.Open(filepath.Join(base, "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := index.Index(s, root, nil); err != nil {
		t.Fatal(err)
	}
	q := New(s).WithRootIdentity(info)
	if err := os.Rename(root, filepath.Join(base, "original")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, root); err != nil {
		t.Fatal(err)
	}
	if _, err := q.Definition(root, "Target"); err == nil {
		t.Fatal("definition accepted a retargeted project root")
	}
}
