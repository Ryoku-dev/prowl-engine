package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/neur0map/prowl/internal/knowledge"
	"github.com/neur0map/prowl/internal/knowledge/okfv01"
)

func TestWorkerChangedScopesNestedProject(t *testing.T) {
	repo, state := t.TempDir(), t.TempDir()
	root := filepath.Join(repo, "app")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.com", "GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.com")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s: %v", args, out, err)
		}
	}
	git("init", "-q")
	for _, name := range []string{"app/main.go", "outside.go"} {
		if err := os.WriteFile(filepath.Join(repo, name), []byte("package main\nfunc Lantern() {}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	git("add", ".")
	git("commit", "-qm", "initial")
	for _, name := range []string{"app/main.go", "app/new file.go", "outside.go", "outside-new.go"} {
		if err := os.WriteFile(filepath.Join(repo, name), []byte("package main\n// TODO: review lantern\nfunc Lantern() { println(1) }\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	w := newWorker()
	defer w.close()
	result, err := w.query(context.Background(), request{Root: root, State: state, Operation: "changed"})
	if err != nil {
		t.Fatal(err)
	}
	var data struct {
		Files []struct {
			File    string `json:"file"`
			Indexed bool   `json:"indexed"`
		} `json:"files"`
	}
	if err := json.Unmarshal(result.Result, &data); err != nil {
		t.Fatal(err)
	}
	if len(data.Files) != 2 || data.Files[0].File != "main.go" || data.Files[1].File != "new file.go" || !data.Files[0].Indexed {
		t.Fatalf("unexpected changed files: %s", result.Result)
	}
	wip, err := w.query(context.Background(), request{Root: root, State: state, Operation: "wip"})
	if err != nil || !bytes.Contains(wip.Result, []byte("TODO: review lantern")) || bytes.Contains(wip.Result, []byte("outside.go")) {
		t.Fatalf("unexpected scoped wip result: %s, %v", wip.Result, err)
	}
	health, err := w.query(context.Background(), request{Root: root, State: state, Operation: "doctor"})
	if err != nil || !bytes.Contains(health.Result, []byte(`"score":`)) || bytes.Contains(health.Result, []byte("outside.go")) {
		t.Fatalf("unexpected scoped health result: %s, %v", health.Result, err)
	}
}

func TestWorkerCommitReviewScopesNestedProject(t *testing.T) {
	repo, state := t.TempDir(), t.TempDir()
	root := filepath.Join(repo, "app")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.com", "GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.com")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s: %v", args, out, err)
		}
	}
	git("init", "-q")
	for _, name := range []string{"app/main.go", "outside.go"} {
		if err := os.WriteFile(filepath.Join(repo, name), []byte("package main\nfunc Lantern() {}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	git("add", ".")
	git("commit", "-qm", "base")
	for _, name := range []string{"app/main.go", "outside.go"} {
		if err := os.WriteFile(filepath.Join(repo, name), []byte("package main\nfunc Lantern() { println(1) }\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	git("add", ".")
	git("commit", "-qm", "change")
	var input bytes.Buffer
	if err := json.NewEncoder(&input).Encode(map[string]any{"root": root, "state": state, "operation": "review-plan", "review": map[string]string{"commit": "HEAD"}}); err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	if err := serve(context.Background(), &input, &output); err != nil {
		t.Fatal(err)
	}
	var reply struct {
		Result struct {
			Scope struct {
				Kind string `json:"kind"`
			} `json:"scope"`
			ChangedPaths []struct {
				NewPath string `json:"new_path"`
			} `json:"changed_paths"`
		} `json:"result"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(output.Bytes(), &reply); err != nil {
		t.Fatal(err)
	}
	if reply.Error != "" || reply.Result.Scope.Kind != "commit" || len(reply.Result.ChangedPaths) != 1 || reply.Result.ChangedPaths[0].NewPath != "main.go" {
		t.Fatalf("unexpected review: %s", output.Bytes())
	}
	if _, err := os.Stat(filepath.Join(repo, ".git", "prowl")); !os.IsNotExist(err) {
		t.Fatalf("committed review wrote to Git metadata: %v", err)
	}
	w := newWorker()
	defer w.close()
	plan, err := w.query(context.Background(), request{Root: root, State: state, Operation: "review-plan", Review: &reviewInput{Base: "HEAD~1", Head: "HEAD"}})
	if err != nil {
		t.Fatal(err)
	}
	var rangePlan struct {
		ReviewID string `json:"review_id"`
		Scope    struct {
			Kind string `json:"kind"`
		} `json:"scope"`
		PrimaryUnits []struct {
			ID string `json:"unit_id"`
		} `json:"primary_units"`
	}
	if err := json.Unmarshal(plan.Result, &rangePlan); err != nil || rangePlan.Scope.Kind != "range" || len(rangePlan.PrimaryUnits) != 1 || bytes.Contains(plan.Result, []byte("outside.go")) {
		t.Fatalf("unexpected range plan: %s, %v", plan.Result, err)
	}
	unit, err := w.query(context.Background(), request{Root: root, State: state, Operation: "review-unit", Query: rangePlan.ReviewID + "/" + rangePlan.PrimaryUnits[0].ID})
	if err != nil || !bytes.Contains(unit.Result, []byte("main.go")) || bytes.Contains(unit.Result, []byte("outside.go")) {
		t.Fatalf("unexpected range unit: %s, %v", unit.Result, err)
	}
	if _, err := w.query(context.Background(), request{Root: root, State: state, Operation: "review-plan", Review: &reviewInput{Base: "--help"}}); err == nil {
		t.Fatal("unsafe ref accepted")
	}
}

func TestWorkerReviewPlanAndUnit(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.com", "GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.com")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s: %v", args, out, err)
		}
	}
	git("init", "-q")
	file := filepath.Join(root, "main.go")
	if err := os.WriteFile(file, []byte("package main\nfunc Lantern() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git("add", "main.go")
	git("commit", "-qm", "initial")
	if err := os.WriteFile(file, []byte("package main\nfunc Lantern() { println(1) }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	w := newWorker()
	defer w.close()
	plan, err := w.query(context.Background(), request{Root: root, State: state, Operation: "review-plan"})
	if err != nil {
		t.Fatal(err)
	}
	if want := int64(len("package main\nfunc Lantern() { println(1) }\n")); plan.Measurement.BaselineBytes != want {
		t.Fatalf("review plan baseline = %d, want %d", plan.Measurement.BaselineBytes, want)
	}
	var data struct {
		ReviewID     string `json:"review_id"`
		PrimaryUnits []struct {
			ID string `json:"unit_id"`
		} `json:"primary_units"`
	}
	if err := json.Unmarshal(plan.Result, &data); err != nil {
		t.Fatal(err)
	}
	if data.ReviewID == "" || len(data.PrimaryUnits) == 0 || data.PrimaryUnits[0].ID == "" {
		t.Fatalf("invalid plan: %s", plan.Result)
	}
	if bytes.Contains(plan.Result, []byte("prowl review")) || !bytes.Contains(plan.Result, []byte("hyakki code review-unit")) {
		t.Fatalf("plan must direct agents to available Hyakki commands: %s", plan.Result)
	}
	if _, err := os.Stat(filepath.Join(root, ".git", "prowl")); !os.IsNotExist(err) {
		t.Fatalf("review wrote to Git metadata: %v", err)
	}
	if _, err := os.Stat(filepath.Join(state, "review", "reviews")); err != nil {
		t.Fatalf("managed review state missing: %v", err)
	}
	w.close()
	w = newWorker()
	defer w.close()
	unit, err := w.query(context.Background(), request{Root: root, State: state, Operation: "review-unit", Query: data.ReviewID + "/" + data.PrimaryUnits[0].ID})
	if err != nil || !bytes.Contains(unit.Result, []byte("main.go")) {
		t.Fatalf("unit = %s: %v", unit.Result, err)
	}
	if bytes.Contains(unit.Result, []byte("prowl review")) {
		t.Fatalf("unit references standalone Prowl: %s", unit.Result)
	}
	checked, err := w.query(context.Background(), request{Root: root, State: state, Operation: "review-check", Query: data.ReviewID, Report: json.RawMessage(`{}`)})
	if err != nil || !bytes.Contains(checked.Result, []byte(`"status":"invalid"`)) {
		t.Fatalf("incomplete report should return an invalid check with diagnostics: %s, %v", checked.Result, err)
	}
	malformed, err := w.query(context.Background(), request{Root: root, State: state, Operation: "review-check", Query: data.ReviewID, Report: json.RawMessage(`{"primary_receipts":[{"context_citations":["not-an-object"]}]}`)})
	if err != nil || !bytes.Contains(malformed.Result, []byte(`"status":"invalid"`)) || !bytes.Contains(malformed.Result, []byte("invalid review report")) {
		t.Fatalf("malformed report must return useful diagnostics: %s, %v", malformed.Result, err)
	}
}

func TestWorkerReviewScopesNestedProject(t *testing.T) {
	repo, state := t.TempDir(), t.TempDir()
	root := filepath.Join(repo, "app")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.com", "GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.com")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s: %v", args, out, err)
		}
	}
	git("init", "-q")
	for _, name := range []string{"app/main.go", "outside.go"} {
		if err := os.WriteFile(filepath.Join(repo, name), []byte("package main\nfunc Lantern() {}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	git("add", ".")
	git("commit", "-qm", "initial")
	for _, name := range []string{"app/main.go", "outside.go"} {
		if err := os.WriteFile(filepath.Join(repo, name), []byte("package main\nfunc Lantern() { println(1) }\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(repo, "outside-untracked.go"), []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	w := newWorker()
	defer w.close()
	plan, err := w.query(context.Background(), request{Root: root, State: state, Operation: "review-plan"})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(plan.Result, []byte("main.go")) || bytes.Contains(plan.Result, []byte("outside.go")) || bytes.Contains(plan.Result, []byte("app/main.go")) {
		t.Fatalf("review must stay within nested project: %s", plan.Result)
	}
	if bytes.Contains(plan.Result, []byte("outside-untracked.go")) {
		t.Fatalf("review included outside untracked file: %s", plan.Result)
	}
	var data struct {
		ReviewID     string `json:"review_id"`
		PrimaryUnits []struct {
			ID string `json:"unit_id"`
		} `json:"primary_units"`
	}
	if err := json.Unmarshal(plan.Result, &data); err != nil || len(data.PrimaryUnits) == 0 {
		t.Fatalf("invalid nested plan: %s: %v", plan.Result, err)
	}
	unit, err := w.query(context.Background(), request{Root: root, State: state, Operation: "review-unit", Query: data.ReviewID + "/" + data.PrimaryUnits[0].ID})
	if err != nil || !bytes.Contains(unit.Result, []byte("main.go")) || bytes.Contains(unit.Result, []byte("outside.go")) {
		t.Fatalf("invalid nested review unit: %s: %v", unit.Result, err)
	}
}

func TestWorkerFindsCppDeclarations(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	src := "struct LanternEntry { int value; };\nenum class LanternMode { Off, On };\nconstexpr int LanternLimit = 47;\n"
	if err := os.WriteFile(filepath.Join(root, "lantern.hpp"), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	w := newWorker()
	defer w.close()
	for _, name := range []string{"LanternEntry", "LanternMode", "LanternLimit"} {
		result, err := w.query(context.Background(), request{Root: root, State: state, Operation: "find", Query: name})
		if err != nil || !bytes.Contains(result.Result, []byte(name)) || !bytes.Contains(result.Result, []byte("lantern.hpp")) {
			t.Fatalf("%s = %s, %v", name, result.Result, err)
		}
	}
}

func TestWorkerFindIncludesShortVariableDeclarationAfterLongComment(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	src := strings.Repeat("// Long documentation line\n", 300) + "export const LANTERN_WINDOW_LIMIT = 47;\n"
	if err := os.WriteFile(filepath.Join(root, "lantern.ts"), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	w := newWorker()
	defer w.close()
	result, err := w.query(context.Background(), request{Root: root, State: state, Operation: "find", Query: "LANTERN_WINDOW_LIMIT"})
	if err != nil {
		t.Fatal(err)
	}
	var hits []struct {
		Name        string `json:"name"`
		Declaration string `json:"declaration"`
		Line        int    `json:"line"`
	}
	if err := json.Unmarshal(result.Result, &hits); err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || hits[0].Line != 301 || hits[0].Declaration != "export const LANTERN_WINDOW_LIMIT = 47;" {
		t.Fatalf("unexpected results: %s", result.Result)
	}
	def, err := w.query(context.Background(), request{Root: root, State: state, Operation: "definition", Query: "LANTERN_WINDOW_LIMIT"})
	if err != nil || !bytes.Contains(def.Result, []byte("export const LANTERN_WINDOW_LIMIT = 47;")) {
		t.Fatalf("definition misses declaration: %s: %v", def.Result, err)
	}
}

func TestWorkerReusesTwoProjectsAndEvictsLeastRecentlyUsed(t *testing.T) {
	type project struct{ root, state, key string }
	projects := make([]project, 3)
	names := []string{"LanternAlpha", "AnchorBeta", "CompassGamma"}
	for i := range projects {
		root, state := t.TempDir(), t.TempDir()
		if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\nfunc "+names[i]+"() {}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		projects[i] = project{root, state, root + "\x00" + state}
	}
	w := newWorker()
	defer w.close()
	query := func(p project) {
		t.Helper()
		if _, err := w.query(context.Background(), request{Root: p.root, State: p.state, Operation: "status"}); err != nil {
			t.Fatal(err)
		}
	}
	query(projects[0])
	first := w.projects[projects[0].key]
	query(projects[1])
	second := w.projects[projects[1].key]
	if len(w.projects) != 2 || w.projects[projects[0].key] != first {
		t.Fatal("alternating projects reopened the first index")
	}
	for i := 0; i < 2; i++ {
		result, err := w.query(context.Background(), request{Root: projects[i].root, State: projects[i].state, Operation: "find", Query: names[i]})
		if err != nil || !bytes.Contains(result.Result, []byte(names[i])) || bytes.Contains(result.Result, []byte(names[1-i])) {
			t.Fatalf("wrong project result: %s, %v", result.Result, err)
		}
	}
	query(projects[0])
	query(projects[2])
	if len(w.projects) != 2 || w.projects[projects[0].key] != first || w.projects[projects[1].key] != nil {
		t.Fatal("least recently used project was not evicted")
	}
	if _, err := second.Store.Counts(); err == nil {
		t.Fatal("evicted project database remains open")
	}
}

func TestWorkerReusesProjectAndRefreshesChanges(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	file := filepath.Join(root, "main.go")
	if err := os.WriteFile(file, []byte("package main\nfunc Lantern() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	worker := newWorker()
	defer worker.close()
	first, err := worker.query(context.Background(), request{Root: root, State: state, Operation: "find", Query: "Lantern"})
	if err != nil || !bytes.Contains(first.Result, []byte("Lantern")) {
		t.Fatalf("first = %s, %v", first.Result, err)
	}
	if err := os.WriteFile(file, []byte("package main\nfunc Lighthouse() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	second, err := worker.query(context.Background(), request{Root: root, State: state, Operation: "find", Query: "Lighthouse"})
	if err != nil || !bytes.Contains(second.Result, []byte("Lighthouse")) {
		t.Fatalf("second = %s, %v", second.Result, err)
	}
	if len(worker.projects) != 1 {
		t.Fatalf("projects = %d", len(worker.projects))
	}
	outline, err := worker.query(context.Background(), request{Root: root, State: state, Operation: "outline", Query: "main.go"})
	if err != nil || !bytes.Contains(outline.Result, []byte("Lighthouse")) {
		t.Fatalf("outline = %s, %v", outline.Result, err)
	}
	if _, err := worker.query(context.Background(), request{Root: root, State: state, Operation: "impact", Query: "main.go"}); err != nil {
		t.Fatalf("impact: %v", err)
	}
	if _, err := json.Marshal(second); err != nil {
		t.Fatal(err)
	}
}

func TestWorkerProtocolContinuesAfterQueryError(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\nfunc Lantern() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var input bytes.Buffer
	enc := json.NewEncoder(&input)
	for _, operation := range []string{"invalid", "find"} {
		if err := enc.Encode(request{Root: root, State: state, Operation: operation, Query: "Lantern"}); err != nil {
			t.Fatal(err)
		}
	}
	var output bytes.Buffer
	if err := serve(context.Background(), &input, &output); err != nil {
		t.Fatal(err)
	}
	decoder := json.NewDecoder(&output)
	var first, second workerResponse
	if err := decoder.Decode(&first); err != nil {
		t.Fatal(err)
	}
	if err := decoder.Decode(&second); err != nil {
		t.Fatal(err)
	}
	if first.Error == "" || second.Error != "" || !bytes.Contains(second.Result, []byte("Lantern")) {
		t.Fatalf("responses = %+v %+v", first, second)
	}
}

func TestWorkerProtocolAcceptsLargeReviewReport(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	report, err := json.Marshal(map[string]string{"notes": strings.Repeat("x", 100_000)})
	if err != nil {
		t.Fatal(err)
	}
	input, err := json.Marshal(request{Root: root, State: state, Operation: "review-check", Query: "bad-id", Report: report})
	if err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	if err := serve(context.Background(), bytes.NewReader(append(input, '\n')), &output); err != nil {
		t.Fatal(err)
	}
	var result workerResponse
	if err := json.Unmarshal(bytes.TrimSpace(output.Bytes()), &result); err != nil {
		t.Fatal(err)
	}
	if result.Error != "" || !bytes.Contains(result.Result, []byte(`"status":"invalid"`)) {
		t.Fatalf("response: %+v", result)
	}
}

func TestListsAndReadsExistingKnowledge(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	dir := filepath.Join(root, ".prowl", "knowledge")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "decision.md"), []byte("---\ntype: Decision\ntitle: Lantern\nprowl:\n  id: lantern\n---\n\nKeep the lantern lit.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	w := newWorker()
	defer w.close()
	list, err := w.query(context.Background(), request{Root: root, State: state, Operation: "knowledge-list"})
	if err != nil || !bytes.Contains(list.Result, []byte("external:0:lantern")) {
		t.Fatalf("list = %s, %v", list.Result, err)
	}
	show, err := w.query(context.Background(), request{Root: root, State: state, Operation: "knowledge-show", Query: "concept:external:0:lantern"})
	if err != nil || !bytes.Contains(show.Result, []byte("Keep the lantern lit")) {
		t.Fatalf("show = %s, %v", show.Result, err)
	}
	show, err = w.query(context.Background(), request{Root: root, State: state, Operation: "knowledge-show", Query: "decision.md"})
	if err != nil || !bytes.Contains(show.Result, []byte("Keep the lantern lit")) {
		t.Fatalf("show by path = %s, %v", show.Result, err)
	}
	if err := os.MkdirAll(filepath.Join(state, "knowledge"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(state, "knowledge", "decision.md"), []byte("---\ntype: Decision\ntitle: Managed\nprowl:\n  id: managed\n---\n\nA separate decision.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := w.query(context.Background(), request{Root: root, State: state, Operation: "knowledge-show", Query: "decision.md"}); err == nil || !strings.Contains(err.Error(), "ambiguous") {
		t.Fatalf("expected ambiguous path error, got %v", err)
	}
	show, err = w.query(context.Background(), request{Root: root, State: state, Operation: "knowledge-show", Query: "external:0:lantern"})
	if err != nil || !bytes.Contains(show.Result, []byte("Keep the lantern lit")) {
		t.Fatalf("show by qualified id = %s, %v", show.Result, err)
	}
	// A managed ID may coincide with an external source-qualified ID.
	if err := os.WriteFile(filepath.Join(state, "knowledge", "decision.md"), []byte("---\ntype: Decision\ntitle: Managed\nprowl:\n  id: external:0:lantern\n---\n\nA separate decision.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	list, err = w.query(context.Background(), request{Root: root, State: state, Operation: "knowledge-list"})
	if err != nil || !bytes.Contains(list.Result, []byte(`"qualified_id":"hyakki:external:0:lantern"`)) {
		t.Fatalf("managed qualified ID unavailable: %s, %v", list.Result, err)
	}
	show, err = w.query(context.Background(), request{Root: root, State: state, Operation: "knowledge-show", Query: "hyakki:external:0:lantern"})
	if err != nil || !bytes.Contains(show.Result, []byte("A separate decision")) {
		t.Fatalf("show managed qualified id = %s, %v", show.Result, err)
	}
	show, err = w.query(context.Background(), request{Root: root, State: state, Operation: "knowledge-show", Query: "external:0:lantern"})
	if err != nil || !bytes.Contains(show.Result, []byte("Keep the lantern lit")) {
		t.Fatalf("show external qualified id after collision = %s, %v", show.Result, err)
	}
}

func TestWorkerFindsKnowledgeCreatedAfterFirstQuery(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	w := newWorker()
	defer w.close()
	if _, err := w.query(context.Background(), request{Root: root, State: state, Operation: "status"}); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, ".prowl", "knowledge")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "decision.md"), []byte("---\ntype: Decision\ntitle: New lantern rule\n---\n\nThe lantern stays lit.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	list, err := w.query(context.Background(), request{Root: root, State: state, Operation: "knowledge-list"})
	if err != nil || !bytes.Contains(list.Result, []byte("New lantern rule")) {
		t.Fatalf("list = %s, %v", list.Result, err)
	}
}

func TestKnowledgeLintIncludesExistingKnowledgeWithoutChangingIt(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	dir := filepath.Join(root, ".prowl", "knowledge")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "decision.md")
	contents := []byte("---\ntype: Decision\ntitle: Lantern\nprowl:\n  id: lantern\n  status: accepted\n---\n\nKeep the lantern lit.\n")
	if err := os.WriteFile(path, contents, 0o600); err != nil {
		t.Fatal(err)
	}
	w := newWorker()
	defer w.close()
	result, err := w.query(context.Background(), request{Root: root, State: state, Operation: "knowledge-lint"})
	if err != nil || !bytes.Contains(result.Result, []byte("knowledge.missing_evidence")) || !bytes.Contains(result.Result, []byte("existing-project")) {
		t.Fatalf("lint = %s, %v", result.Result, err)
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(contents, after) {
		t.Fatalf("knowledge changed: %v", err)
	}
}

func TestReviewExistingKnowledgeProposalWithoutChangingIt(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	dir := filepath.Join(root, ".prowl")
	repo := knowledge.NewRepository(filepath.Join(dir, "knowledge"), okfv01.Codec{})
	if err := repo.Init(); err != nil {
		t.Fatal(err)
	}
	candidate := filepath.Join(t.TempDir(), "candidate.md")
	if err := os.WriteFile(candidate, []byte("---\ntype: Decision\ntitle: Lantern\nprowl:\n  id: lantern\n---\n\nKeep it lit.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	inbox := knowledge.NewReviewInbox(filepath.Join(dir, "proposals"), repo)
	proposedAt := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	proposal, _, err := inbox.Propose(candidate, "decision.md", "test", root, nil, proposedAt)
	if err != nil {
		t.Fatal(err)
	}
	w := newWorker()
	defer w.close()
	managed := knowledge.NewRepository(filepath.Join(state, "knowledge"), okfv01.Codec{})
	if err := managed.Init(); err != nil {
		t.Fatal(err)
	}
	managedInbox := knowledge.NewReviewInbox(filepath.Join(state, "proposals"), managed)
	managedProposal, _, err := managedInbox.Propose(candidate, "decision.md", "test", root, nil, proposedAt)
	if err != nil || managedProposal.ID != proposal.ID {
		t.Fatalf("managed proposal = %+v, %v", managedProposal, err)
	}
	list, err := w.query(context.Background(), request{Root: root, State: state, Operation: "knowledge-proposals"})
	if err != nil || !bytes.Contains(list.Result, []byte("external:0:"+proposal.ID)) {
		t.Fatalf("list = %s, %v", list.Result, err)
	}
	show, err := w.query(context.Background(), request{Root: root, State: state, Operation: "knowledge-proposal-show", Query: "external:0:" + proposal.ID})
	if err != nil || !bytes.Contains(show.Result, []byte("Keep it lit")) || !bytes.Contains(show.Result, []byte("version")) {
		t.Fatalf("show = %s, %v", show.Result, err)
	}
	showManaged, err := w.query(context.Background(), request{Root: root, State: state, Operation: "knowledge-proposal-show", Query: proposal.ID})
	if err != nil || !bytes.Contains(showManaged.Result, []byte(`"source":"hyakki"`)) {
		t.Fatalf("managed show = %s, %v", showManaged.Result, err)
	}
	after, err := inbox.List()
	if err != nil || len(after) != 1 || after[0].Status != "proposed" {
		t.Fatalf("proposal changed = %+v, %v", after, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "knowledge", "decision.md")); !os.IsNotExist(err) {
		t.Fatalf("accepted knowledge changed: %v", err)
	}
}

func TestReviewRefusesSymlinkedInbox(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	dir := filepath.Join(root, ".prowl")
	repo := knowledge.NewRepository(filepath.Join(dir, "knowledge"), okfv01.Codec{})
	if err := repo.Init(); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(dir, "proposals")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	w := newWorker()
	defer w.close()
	if _, err := w.query(context.Background(), request{Root: root, State: state, Operation: "knowledge-proposals"}); err == nil {
		t.Fatal("symlinked inbox was accepted")
	}
}

func TestManagedProposalIsReviewableWithoutAcceptingIt(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	w := newWorker()
	defer w.close()
	result, err := w.query(context.Background(), request{
		Root: root, State: state, Operation: "knowledge-propose",
		Proposal: &proposalInput{Target: "decisions/lantern.md", Candidate: "---\ntype: Decision\ntitle: Lantern\nprowl:\n  id: lantern\n---\n\nKeep it lit.\n"},
	})
	if err != nil {
		t.Fatalf("propose: %v", err)
	}
	var review struct {
		Proposal      knowledge.Proposal `json:"proposal"`
		Version, Diff string
	}
	if err := json.Unmarshal(result.Result, &review); err != nil {
		t.Fatal(err)
	}
	if review.Proposal.Status != "proposed" || review.Version == "" || !strings.Contains(review.Diff, "+Keep it lit.") {
		t.Fatalf("review = %+v", review)
	}
	if _, err := os.Stat(filepath.Join(state, "knowledge", "decisions", "lantern.md")); !os.IsNotExist(err) {
		t.Fatalf("draft became accepted: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, ".prowl")); !os.IsNotExist(err) {
		t.Fatalf("project changed: %v", err)
	}
	show, err := w.query(context.Background(), request{Root: root, State: state, Operation: "knowledge-proposal-show", Query: review.Proposal.ID})
	if err != nil || !bytes.Contains(show.Result, []byte(review.Version)) {
		t.Fatalf("show = %s, %v", show.Result, err)
	}
	if _, err := w.query(context.Background(), request{Root: root, State: state, Operation: "knowledge-propose", Proposal: &proposalInput{Target: "../escape.md", Candidate: "invalid"}}); err == nil {
		t.Fatal("invalid draft accepted")
	}
}

func TestManagedProposalRefusesSymlinkedDirectories(t *testing.T) {
	root, state, outside := t.TempDir(), t.TempDir(), t.TempDir()
	if err := os.Symlink(outside, filepath.Join(state, "proposals")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	w := newWorker()
	defer w.close()
	_, err := w.query(context.Background(), request{Root: root, State: state, Operation: "knowledge-propose", Proposal: &proposalInput{Target: "decision.md", Candidate: "---\ntype: Decision\ntitle: Test\n---\n\nTest.\n"}})
	if err == nil {
		t.Fatal("symlinked proposal directory accepted")
	}
	entries, err := os.ReadDir(outside)
	if err != nil || len(entries) != 0 {
		t.Fatalf("outside directory changed: %v %v", entries, err)
	}
}

func TestManagedDecisionRequiresReviewedVersion(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	w := newWorker()
	defer w.close()
	draft, err := w.query(context.Background(), request{Root: root, State: state, Operation: "knowledge-propose", Proposal: &proposalInput{Target: "decision.md", Candidate: "---\ntype: Decision\ntitle: Lantern\nprowl:\n  id: lantern\n---\n\nKeep it lit.\n"}})
	if err != nil {
		t.Fatal(err)
	}
	var review struct {
		Proposal knowledge.Proposal `json:"proposal"`
		Version  string             `json:"version"`
	}
	if err := json.Unmarshal(draft.Result, &review); err != nil {
		t.Fatal(err)
	}
	decision := &decisionInput{ID: review.Proposal.ID, Action: "accept", Version: strings.Repeat("0", 64), IdempotencyKey: "test-review"}
	if _, err := w.query(context.Background(), request{Root: root, State: state, Operation: "knowledge-decide", Decision: decision}); err == nil {
		t.Fatal("stale review accepted")
	}
	if _, err := os.Stat(filepath.Join(state, "knowledge", "decision.md")); !os.IsNotExist(err) {
		t.Fatalf("stale decision changed knowledge: %v", err)
	}
	decision.Version = review.Version
	accepted, err := w.query(context.Background(), request{Root: root, State: state, Operation: "knowledge-decide", Decision: decision})
	if err != nil || !bytes.Contains(accepted.Result, []byte(`"status":"accepted"`)) {
		t.Fatalf("accept = %s, %v", accepted.Result, err)
	}
	if _, err := os.Stat(filepath.Join(state, "knowledge", "decision.md")); err != nil {
		t.Fatalf("accepted document missing: %v", err)
	}
	shown, err := w.query(context.Background(), request{Root: root, State: state, Operation: "knowledge-show", Query: "lantern"})
	if err != nil || !bytes.Contains(shown.Result, []byte("Keep it lit")) {
		t.Fatalf("accepted knowledge unavailable: %s, %v", shown.Result, err)
	}
	contextResult, err := w.query(context.Background(), request{Root: root, State: state, Operation: "context", Query: "Lantern"})
	if err != nil || !bytes.Contains(contextResult.Result, []byte("concept:lantern")) {
		t.Fatalf("accepted context unavailable: %s, %v", contextResult.Result, err)
	}
	replayed, err := w.query(context.Background(), request{Root: root, State: state, Operation: "knowledge-decide", Decision: decision})
	if err != nil || !bytes.Contains(replayed.Result, []byte(`"idempotent":true`)) {
		t.Fatalf("replay = %s, %v", replayed.Result, err)
	}
	decision.ID = "external:0:" + review.Proposal.ID
	if _, err := w.query(context.Background(), request{Root: root, State: state, Operation: "knowledge-decide", Decision: decision}); err == nil {
		t.Fatal("external proposal decision accepted")
	}
}

func TestManagedDecisionRefusesToOverwriteChangedKnowledge(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	if err := os.MkdirAll(filepath.Join(state, "knowledge"), 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(state, "knowledge", "decision.md")
	original := []byte("---\ntype: Decision\ntitle: Lantern\nprowl:\n  id: lantern\n---\n\nOld.\n")
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	w := newWorker()
	defer w.close()
	draft, err := w.query(context.Background(), request{Root: root, State: state, Operation: "knowledge-propose", Proposal: &proposalInput{Target: "decision.md", Candidate: "---\ntype: Decision\ntitle: Lantern\nprowl:\n  id: lantern\n---\n\nNew.\n"}})
	if err != nil {
		t.Fatal(err)
	}
	var review struct {
		Proposal knowledge.Proposal `json:"proposal"`
		Version  string             `json:"version"`
	}
	if err := json.Unmarshal(draft.Result, &review); err != nil {
		t.Fatal(err)
	}
	changed := append(original, []byte("Human update.\n")...)
	if err := os.WriteFile(path, changed, 0o600); err != nil {
		t.Fatal(err)
	}
	decision := &decisionInput{ID: review.Proposal.ID, Action: "accept", Version: review.Version, IdempotencyKey: "review-changed"}
	if _, err := w.query(context.Background(), request{Root: root, State: state, Operation: "knowledge-decide", Decision: decision}); err == nil {
		t.Fatal("changed knowledge overwritten")
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(after, changed) {
		t.Fatalf("knowledge changed: %v", err)
	}
}

func TestManagedDecisionCanRejectWithoutCreatingKnowledge(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	w := newWorker()
	defer w.close()
	draft, err := w.query(context.Background(), request{Root: root, State: state, Operation: "knowledge-propose", Proposal: &proposalInput{Target: "decision.md", Candidate: "---\ntype: Decision\ntitle: Lantern\n---\n\nDo not accept.\n"}})
	if err != nil {
		t.Fatal(err)
	}
	var review struct {
		Proposal knowledge.Proposal `json:"proposal"`
		Version  string             `json:"version"`
	}
	if err := json.Unmarshal(draft.Result, &review); err != nil {
		t.Fatal(err)
	}
	decision := &decisionInput{ID: review.Proposal.ID, Action: "reject", Version: review.Version, IdempotencyKey: "reject-review"}
	result, err := w.query(context.Background(), request{Root: root, State: state, Operation: "knowledge-decide", Decision: decision})
	if err != nil || !bytes.Contains(result.Result, []byte(`"status":"rejected"`)) {
		t.Fatalf("reject = %s, %v", result.Result, err)
	}
	if _, err := os.Stat(filepath.Join(state, "knowledge", "decision.md")); !os.IsNotExist(err) {
		t.Fatalf("rejection changed knowledge: %v", err)
	}
}

func TestQueryUsesManagedStateAndFindsSymbols(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\nfunc Lantern() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	result, err := run(context.Background(), request{Root: root, State: state, Operation: "find", Query: "Lantern"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(result.Result), "Lantern") || result.Measurement.BaselineBytes == 0 {
		t.Fatalf("result = %+v", result)
	}
	if _, err := os.Stat(filepath.Join(root, ".prowl")); !os.IsNotExist(err) {
		t.Fatalf("unexpected project state: %v", err)
	}
}

func TestWorkerReferencesPreserveColumnsAndExcludeShadowedAlias(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "store.ts"), []byte("export function Save() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	source := "import { Save as persist } from './store';\npersist(); function shadow(persist: () => void) { persist(); } persist();\n"
	if err := os.WriteFile(filepath.Join(root, "caller.ts"), []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	w := newWorker()
	defer w.close()
	result, err := w.query(context.Background(), request{Root: root, State: state, Operation: "references", Query: "Save"})
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		CallSites []struct {
			File     string `json:"file"`
			Line     int    `json:"line"`
			Column   int    `json:"column"`
			Evidence string `json:"evidence"`
		} `json:"call_sites"`
	}
	if err := json.Unmarshal(result.Result, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.CallSites) != 2 || got.CallSites[0].Column == got.CallSites[1].Column || got.CallSites[0].Evidence != "syntax_alias" || got.CallSites[1].Evidence != "syntax_alias" {
		t.Fatalf("unexpected worker results: %s", result.Result)
	}
}

func TestWorkerReferencesPagination(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "definition.ts"), []byte("export function Save() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var source strings.Builder
	source.WriteString("function callers() {\n")
	for i := 0; i < 65; i++ {
		source.WriteString("Save();\n")
	}
	source.WriteString("}\n")
	if err := os.WriteFile(filepath.Join(root, "caller.ts"), []byte(source.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	w := newWorker()
	defer w.close()
	offset := 0
	total := 0
	generation := ""
	for page := 0; page < 3; page++ {
		result, err := w.query(context.Background(), request{Root: root, State: state, Operation: "references", Query: "Save", ReferenceOffset: offset, ReferenceLimit: 25, ReferenceGeneration: generation})
		if err != nil {
			t.Fatal(err)
		}
		var got struct {
			CallSites []struct {
				Line int `json:"line"`
			} `json:"call_sites"`
			NextOffset *int   `json:"next_offset"`
			Generation string `json:"generation"`
		}
		if err := json.Unmarshal(result.Result, &got); err != nil {
			t.Fatal(err)
		}
		if got.Generation == "" || (generation != "" && got.Generation != generation) {
			t.Fatalf("unstable generation: %s", result.Result)
		}
		generation = got.Generation
		total += len(got.CallSites)
		if page < 2 {
			if got.NextOffset == nil || *got.NextOffset != offset+25 {
				t.Fatalf("missing continuation: %s", result.Result)
			}
			offset = *got.NextOffset
		} else if got.NextOffset != nil {
			t.Fatalf("unexpected continuation: %s", result.Result)
		}
	}
	if total != 65 {
		t.Fatalf("got %d call sites", total)
	}
}

func TestWorkerReferencesThroughNamedReexports(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	for name, source := range map[string]string{
		"store.ts":  "export function Save() {}\n",
		"barrel.ts": "export { Save as persist } from './store';\n",
		"second.ts": "export { persist as commit } from './barrel';\n",
		"caller.ts": "import { commit as perform } from './second';\nperform();\n",
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(source), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	w := newWorker()
	defer w.close()
	result, err := w.query(context.Background(), request{Root: root, State: state, Operation: "references", Query: "Save"})
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		CallSites []struct {
			File     string `json:"file"`
			Evidence string `json:"evidence"`
		} `json:"call_sites"`
	}
	if err := json.Unmarshal(result.Result, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.CallSites) != 1 || got.CallSites[0].File != "caller.ts" || got.CallSites[0].Evidence != "syntax_alias" {
		t.Fatalf("unexpected worker results: %s", result.Result)
	}
}

func TestWorkerReferencesNestedGoModule(t *testing.T) {
	t.Setenv("GOWORK", "auto")
	root, state := t.TempDir(), t.TempDir()
	files := map[string]string{
		"go.work":               "go 1.23\nuse (\n .\n ./nested\n)\n",
		"go.mod":                "module example.com/root\n",
		"nested/go.mod":         "module example.com/child\n",
		"nested/store/store.go": "package store\nfunc Save() {}\n",
		"app/main.go":           "package app\nimport st \"example.com/child/store\"\nfunc run() { st.Save() }\n",
	}
	for name, source := range files {
		file := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(source), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	w := newWorker()
	defer w.close()
	result, err := w.query(context.Background(), request{Root: root, State: state, Operation: "references", Query: "Save"})
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		CallSites []struct {
			File     string `json:"file"`
			Evidence string `json:"evidence"`
		} `json:"call_sites"`
	}
	if err := json.Unmarshal(result.Result, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.CallSites) != 1 || got.CallSites[0].File != "app/main.go" || got.CallSites[0].Evidence != "import_candidate" {
		t.Fatalf("nested module import not identified: %s", result.Result)
	}
}

func TestWorkerReferencesMultilineImportAcrossIndexChunks(t *testing.T) {
	for _, tc := range []struct{ name, definition, caller string }{
		{"typescript", "export function Save() {}\n", "import {\n" + strings.Repeat("  // filler\n", 39) + "  Save as persist\n} from './definition';\npersist();\n"},
		{"python", "def Save():\n    pass\n", "from definition import (\n" + strings.Repeat("    # filler\n", 39) + "    Save as persist,\n)\npersist()\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, state := t.TempDir(), t.TempDir()
			ext := ".ts"
			if tc.name == "python" {
				ext = ".py"
			}
			if err := os.WriteFile(filepath.Join(root, "definition"+ext), []byte(tc.definition), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, "caller"+ext), []byte(tc.caller), 0o600); err != nil {
				t.Fatal(err)
			}
			w := newWorker()
			defer w.close()
			result, err := w.query(context.Background(), request{Root: root, State: state, Operation: "references", Query: "Save"})
			if err != nil {
				t.Fatal(err)
			}
			var got struct {
				CallSites []struct {
					File     string `json:"file"`
					Line     int    `json:"line"`
					Evidence string `json:"evidence"`
				} `json:"call_sites"`
			}
			if err := json.Unmarshal(result.Result, &got); err != nil {
				t.Fatal(err)
			}
			if len(got.CallSites) != 1 || got.CallSites[0].File != "caller"+ext || got.CallSites[0].Line != 43 || got.CallSites[0].Evidence != "syntax_alias" {
				t.Fatalf("split import reference missing: %s", result.Result)
			}
		})
	}
}

func TestWorkerCallersAcrossGoWorkspaceModules(t *testing.T) {
	t.Setenv("GOWORK", "auto")
	root, state := t.TempDir(), t.TempDir()
	files := map[string]string{
		"go.work":            "go 1.23\nuse (\n ./app\n ./lib\n)\n",
		"app/go.mod":         "module example.com/app\n\ngo 1.23\n",
		"app/main.go":        "package app\nimport \"example.com/lib/store\"\nfunc Run() { store.Save() }\n",
		"lib/go.mod":         "module example.com/lib\n\ngo 1.23\n",
		"lib/store/store.go": "package store\nfunc Save() {}\n",
	}
	for name, source := range files {
		file := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(source), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	w := newWorker()
	defer w.close()
	result, err := w.query(context.Background(), request{Root: root, State: state, Operation: "callers", Query: "lib/store/store.go"})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(result.Result, []byte("app/main.go")) {
		t.Fatalf("workspace caller missing: %s", result.Result)
	}
}

func TestWorkerCallersAcrossGoLocalReplacement(t *testing.T) {
	t.Setenv("GOWORK", "off")
	root, state := t.TempDir(), t.TempDir()
	files := map[string]string{
		"go.mod":             "module example.com/app\n\ngo 1.23\n\nrequire example.com/lib v0.0.0\nreplace example.com/lib => ./lib\n",
		"main.go":            "package app\nimport \"example.com/lib/store\"\nfunc Run() { store.Save() }\n",
		"lib/go.mod":         "module example.com/lib\n\ngo 1.23\n",
		"lib/store/store.go": "package store\nfunc Save() {}\n",
	}
	for name, source := range files {
		file := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(source), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	w := newWorker()
	defer w.close()
	result, err := w.query(context.Background(), request{Root: root, State: state, Operation: "callers", Query: "lib/store/store.go"})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(result.Result, []byte("main.go")) {
		t.Fatalf("local replacement caller missing: %s", result.Result)
	}
}

func TestWorkerRefreshesGoWorkspaceMode(t *testing.T) {
	t.Setenv("GOWORK", "auto")
	root, state := t.TempDir(), t.TempDir()
	files := map[string]string{
		"go.work":            "go 1.23\nuse (\n ./app\n ./lib\n)\n",
		"app/go.mod":         "module example.com/app\n\ngo 1.23\n",
		"app/main.go":        "package app\nimport \"example.com/lib/store\"\nfunc Run() { store.Save() }\n",
		"lib/go.mod":         "module example.com/lib\n\ngo 1.23\n",
		"lib/store/store.go": "package store\nfunc Save() {}\n",
	}
	for name, source := range files {
		file := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(source), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	w := newWorker()
	defer w.close()
	get := func() []byte {
		t.Helper()
		result, err := w.query(context.Background(), request{Root: root, State: state, Operation: "callers", Query: "lib/store/store.go"})
		if err != nil {
			t.Fatal(err)
		}
		return result.Result
	}
	if result := get(); !bytes.Contains(result, []byte("app/main.go")) {
		t.Fatalf("workspace caller missing: %s", result)
	}
	t.Setenv("GOWORK", "off")
	if result := get(); bytes.Contains(result, []byte("app/main.go")) {
		t.Fatalf("stale workspace caller: %s", result)
	}
}

func TestWorkerReferencesThroughGoReplacementWithDifferentModulePath(t *testing.T) {
	t.Setenv("GOWORK", "off")
	root, state := t.TempDir(), t.TempDir()
	files := map[string]string{
		"go.mod":             "module example.com/app\n\ngo 1.23\n\nrequire example.com/lib v0.0.0\nreplace example.com/lib => ./lib\n",
		"main.go":            "package app\nimport store \"example.com/lib/store\"\nfunc Run() { store.Save() }\n",
		"lib/go.mod":         "module example.com/other\n\ngo 1.23\n",
		"lib/store/store.go": "package store\nfunc Save() {}\n",
	}
	for name, source := range files {
		file := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(source), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	w := newWorker()
	defer w.close()
	result, err := w.query(context.Background(), request{Root: root, State: state, Operation: "references", Query: "Save"})
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		CallSites []struct {
			File     string `json:"file"`
			Evidence string `json:"evidence"`
		} `json:"call_sites"`
	}
	if err := json.Unmarshal(result.Result, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.CallSites) != 1 || got.CallSites[0].File != "main.go" || got.CallSites[0].Evidence != "import_candidate" {
		t.Fatalf("replacement call not identified: %s", result.Result)
	}
}

func TestWorkerReferencePaginationDetectsChangedIndex(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	for name, content := range map[string]string{"definition.ts": "export function Save() {}\n", "b.ts": "Save();\n", "c.ts": "Save();\n"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	w := newWorker()
	defer w.close()
	page, err := w.query(context.Background(), request{Root: root, State: state, Operation: "references", Query: "Save", ReferenceLimit: 1})
	if err != nil {
		t.Fatal(err)
	}
	var first struct {
		Generation string `json:"generation"`
		NextOffset *int   `json:"next_offset"`
	}
	if err := json.Unmarshal(page.Result, &first); err != nil {
		t.Fatal(err)
	}
	if first.Generation == "" || first.NextOffset == nil {
		t.Fatalf("invalid first page: %s", page.Result)
	}
	if _, err := w.query(context.Background(), request{Root: root, State: state, Operation: "references", Query: "Save", ReferenceOffset: *first.NextOffset, ReferenceLimit: 1}); err == nil {
		t.Fatal("continuation without generation must be rejected")
	}
	if err := os.WriteFile(filepath.Join(root, "a.ts"), []byte("Save();\n"), 0600); err != nil {
		t.Fatal(err)
	}
	page, err = w.query(context.Background(), request{Root: root, State: state, Operation: "references", Query: "Save", ReferenceOffset: *first.NextOffset, ReferenceLimit: 1, ReferenceGeneration: first.Generation})
	if err != nil {
		t.Fatal(err)
	}
	var stale struct {
		Stale     bool              `json:"stale"`
		CallSites []json.RawMessage `json:"call_sites"`
	}
	if err := json.Unmarshal(page.Result, &stale); err != nil {
		t.Fatal(err)
	}
	if !stale.Stale || len(stale.CallSites) != 0 {
		t.Fatalf("expected stale marker without sites: %s", page.Result)
	}
}

func TestWorkerReferencePaginationBeyondOrderedPrefix(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "definition.ts"), []byte("export function Save() {}\nexport function Drop() {}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2060; i++ {
		if err := os.WriteFile(filepath.Join(root, fmt.Sprintf("file%04d.ts", i)), []byte("Save();\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	w := newWorker()
	defer w.close()
	page, err := w.query(context.Background(), request{Root: root, State: state, Operation: "references", Query: "Save", ReferenceLimit: 1})
	if err != nil {
		t.Fatal(err)
	}
	var first struct {
		Generation string `json:"generation"`
		CallSites  []struct {
			File string `json:"file"`
		} `json:"call_sites"`
	}
	if err := json.Unmarshal(page.Result, &first); err != nil || first.Generation == "" || len(first.CallSites) != 1 || first.CallSites[0].File != "file0000.ts" {
		t.Fatalf("first page: %s, %v", page.Result, err)
	}
	page, err = w.query(context.Background(), request{Root: root, State: state, Operation: "references", Query: "Save", ReferenceOffset: 2049, ReferenceLimit: 1, ReferenceGeneration: first.Generation})
	if err != nil {
		t.Fatal(err)
	}
	var deep struct {
		Generation string `json:"generation"`
		NextOffset *int   `json:"next_offset"`
		NextCursor string `json:"next_cursor"`
		CallSites  []struct {
			File string `json:"file"`
		} `json:"call_sites"`
	}
	if err := json.Unmarshal(page.Result, &deep); err != nil || deep.Generation != first.Generation || deep.NextOffset == nil || *deep.NextOffset != 2050 || deep.NextCursor == "" || len(deep.CallSites) != 1 || deep.CallSites[0].File != "file2049.ts" {
		t.Fatalf("deep page: %s, %v", page.Result, err)
	}
	page, err = w.query(context.Background(), request{Root: root, State: state, Operation: "references", Query: "Save", ReferenceCursor: deep.NextCursor, ReferenceLimit: 1})
	if err != nil {
		t.Fatal(err)
	}
	var next struct {
		CallSites []struct {
			File string `json:"file"`
		} `json:"call_sites"`
	}
	if err := json.Unmarshal(page.Result, &next); err != nil || len(next.CallSites) != 1 || next.CallSites[0].File != "file2050.ts" {
		t.Fatalf("cursor page: %s, %v", page.Result, err)
	}
	parts := strings.Split(deep.NextCursor, ".")
	if len(parts) != 2 {
		t.Fatal("bad cursor format")
	}
	replacement := "A"
	if strings.HasPrefix(parts[1], replacement) {
		replacement = "B"
	}
	for _, bad := range []request{
		{Root: root, State: state, Operation: "references", Query: "Save", ReferenceCursor: parts[0] + "." + replacement + parts[1][1:], ReferenceLimit: 1},
		{Root: root, State: state, Operation: "references", Query: "Drop", ReferenceCursor: deep.NextCursor, ReferenceLimit: 1},
		{Root: root, State: state, Operation: "references", Query: "Save", ReferenceCursor: deep.NextCursor, ReferenceLimit: 2},
	} {
		if _, err := w.query(context.Background(), bad); err == nil {
			t.Fatal("invalid cursor accepted")
		}
	}
	otherRoot, otherState := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(otherRoot, "definition.ts"), []byte("export function Save() {}\nSave(); Save();\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cross, err := w.query(context.Background(), request{Root: otherRoot, State: otherState, Operation: "references", Query: "Save", ReferenceCursor: deep.NextCursor, ReferenceLimit: 1})
	if err == nil {
		var rejected struct {
			Stale     bool              `json:"stale"`
			CallSites []json.RawMessage `json:"call_sites"`
		}
		if err := json.Unmarshal(cross.Result, &rejected); err != nil || !rejected.Stale || len(rejected.CallSites) != 0 {
			t.Fatalf("cross-project cursor accepted: %s, %v", cross.Result, err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "file0000.ts"), []byte("Save(); Save();\n"), 0600); err != nil {
		t.Fatal(err)
	}
	page, err = w.query(context.Background(), request{Root: root, State: state, Operation: "references", Query: "Save", ReferenceCursor: deep.NextCursor, ReferenceLimit: 1})
	if err != nil {
		t.Fatal(err)
	}
	var stale struct {
		Stale     bool              `json:"stale"`
		CallSites []json.RawMessage `json:"call_sites"`
	}
	if err := json.Unmarshal(page.Result, &stale); err != nil || !stale.Stale || len(stale.CallSites) != 0 {
		t.Fatalf("stale deep page: %s, %v", page.Result, err)
	}
}

func TestWorkerAliasReferencesCursor(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	for name, content := range map[string]string{
		"definition.ts": "export function Save() {}\n",
		"caller.ts":     "import { Save as persist } from './definition';\npersist(); persist();\n",
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	w := newWorker()
	defer w.close()
	page, err := w.query(context.Background(), request{Root: root, State: state, Operation: "references", Query: "Save", ReferenceLimit: 1})
	if err != nil {
		t.Fatal(err)
	}
	var first struct {
		NextOffset *int              `json:"next_offset"`
		NextCursor string            `json:"next_cursor"`
		Generation string            `json:"generation"`
		CallSites  []json.RawMessage `json:"call_sites"`
	}
	if err := json.Unmarshal(page.Result, &first); err != nil || first.NextOffset == nil || first.NextCursor == "" || len(first.CallSites) != 1 {
		t.Fatalf("alias page: %s, %v", page.Result, err)
	}
	page, err = w.query(context.Background(), request{Root: root, State: state, Operation: "references", Query: "Save", ReferenceOffset: *first.NextOffset, ReferenceGeneration: first.Generation, ReferenceLimit: 1})
	if err != nil {
		t.Fatal(err)
	}
	var next struct {
		CallSites []json.RawMessage `json:"call_sites"`
	}
	if err := json.Unmarshal(page.Result, &next); err != nil || len(next.CallSites) != 1 {
		t.Fatalf("alias continuation: %s, %v", page.Result, err)
	}
	cursorPage, err := w.query(context.Background(), request{Root: root, State: state, Operation: "references", Query: "Save", ReferenceCursor: first.NextCursor, ReferenceLimit: 1})
	if err != nil {
		t.Fatal(err)
	}
	var viaCursor struct {
		CallSites []json.RawMessage `json:"call_sites"`
	}
	if err := json.Unmarshal(cursorPage.Result, &viaCursor); err != nil || len(viaCursor.CallSites) != 1 || string(viaCursor.CallSites[0]) != string(next.CallSites[0]) {
		t.Fatalf("cursor differs from offset: %s vs %s, %v", cursorPage.Result, page.Result, err)
	}
}

func TestWorkerChangedInUnbornRepository(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	cmd := exec.Command("git", "init", "-q", root)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %s: %v", out, err)
	}
	for _, name := range []string{"staged.go", "untracked.go"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("package sample\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	cmd = exec.Command("git", "-C", root, "add", "staged.go")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git add: %s: %v", out, err)
	}
	w := newWorker()
	defer w.close()
	result, err := w.query(context.Background(), request{Root: root, State: state, Operation: "changed"})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(result.Result, []byte(`"base":"unborn"`)) || !bytes.Contains(result.Result, []byte(`"staged.go"`)) || !bytes.Contains(result.Result, []byte(`"untracked.go"`)) {
		t.Fatalf("missing changed files: %s", result.Result)
	}
}

func TestWorkerChangedIgnoresStagedChangeRevertedInWorkingTree(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.com", "GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.com")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git: %s: %v", out, err)
		}
	}
	git("init", "-q")
	file := filepath.Join(root, "main.go")
	if err := os.WriteFile(file, []byte("package sample\n"), 0600); err != nil {
		t.Fatal(err)
	}
	git("add", "main.go")
	git("commit", "-qm", "base")
	if err := os.WriteFile(file, []byte("package changed\n"), 0600); err != nil {
		t.Fatal(err)
	}
	git("add", "main.go")
	if err := os.WriteFile(file, []byte("package sample\n"), 0600); err != nil {
		t.Fatal(err)
	}
	w := newWorker()
	defer w.close()
	result, err := w.query(context.Background(), request{Root: root, State: state, Operation: "changed"})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(result.Result, []byte(`"base":"HEAD"`)) || bytes.Contains(result.Result, []byte(`"main.go"`)) {
		t.Fatalf("unexpected changed files: %s", result.Result)
	}
}

func TestChangedGitOutputBoundPreservesFilenames(t *testing.T) {
	root := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", root).CombinedOutput(); err != nil {
		t.Fatalf("git init: %s: %v", out, err)
	}
	for _, name := range []string{"one\nfile.go", "two file.go"} {
		if err := os.WriteFile(filepath.Join(root, name), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	command := func() *exec.Cmd { return exec.Command("git", "-C", root, "ls-files", "--others", "-z") }
	got, err := runChangedGit(command(), 100)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "one\nfile.go\x00two file.go\x00" {
		t.Fatalf("unexpected file names: %q", got)
	}
	_, err = runChangedGit(command(), 4)
	if !errors.Is(err, errChangedOutputLimit) {
		t.Fatalf("expected output limit error, got %v", err)
	}
}

func TestChangedGitFailureIncludesDiagnostic(t *testing.T) {
	cmd := exec.Command("git", "-C", t.TempDir(), "ls-files")
	_, err := runChangedGit(cmd, 1024)
	if err == nil || !strings.Contains(err.Error(), "not a git repository") {
		t.Fatalf("expected actionable git diagnostic, got %v", err)
	}
}

func TestChangedGitCancellationAndDiagnosticLimit(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := runChangedGit(exec.CommandContext(ctx, "git", "status"), 1024)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
	var diagnostic changedDiagnostic
	input := bytes.Repeat([]byte("x"), 8192)
	if n, err := diagnostic.Write(input); err != nil || n != len(input) || diagnostic.buffer.Len() != 4096 {
		t.Fatalf("diagnostic not bounded: %d %d %v", n, diagnostic.buffer.Len(), err)
	}
}

func TestWorkerChangedReportsNonRepositoryError(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package sample\n"), 0600); err != nil {
		t.Fatal(err)
	}
	w := newWorker()
	defer w.close()
	_, err := w.query(context.Background(), request{Root: root, State: state, Operation: "changed"})
	if err == nil || !strings.Contains(err.Error(), "not a git repository") {
		t.Fatalf("expected repository diagnostic, got %v", err)
	}
}
