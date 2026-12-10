//go:build linux

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"github.com/neur0map/prowl/internal/review"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestEphemeralReviewStateRejectsSymlinkAndUnsafeModes(t *testing.T) {
	temp := t.TempDir()
	t.Setenv("TMPDIR", temp)
	key := strings.Repeat("a", 64)
	name := filepath.Join(temp, "hyakki-review-"+key)
	outside := t.TempDir()
	if err := os.Symlink(outside, name); err != nil {
		t.Fatal(err)
	}
	if _, _, closeState, err := openEphemeralReviewState(key); err == nil {
		closeState()
		t.Fatal("accepted symlink state directory")
	}
	if err := os.Remove(name); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(name, 0755); err != nil {
		t.Fatal(err)
	}
	if _, _, closeState, err := openEphemeralReviewState(key); err == nil {
		closeState()
		t.Fatal("accepted nonprivate state directory")
	}
	if err := os.Chmod(name, 0700); err != nil {
		t.Fatal(err)
	}
	root, _, closeState, err := openEphemeralReviewState(key)
	if err != nil {
		t.Fatal(err)
	}
	defer closeState()
	if err := root.Mkdir("test", 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(name, "test")); err != nil {
		t.Fatal(err)
	}
}

func TestEphemeralReviewAcrossProcesses(t *testing.T) {
	root, temp := t.TempDir(), t.TempDir()
	git := func(args ...string) {
		t.Helper()
		c := exec.Command("git", args...)
		c.Dir = root
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s: %v", args, out, err)
		}
	}
	git("init", "-q")
	git("config", "user.email", "test@example.invalid")
	git("config", "user.name", "Test")
	file := filepath.Join(root, "main.go")
	if err := os.WriteFile(file, []byte("package main\nfunc value() int { return 1 }\n"), 0600); err != nil {
		t.Fatal(err)
	}
	git("add", "main.go")
	git("commit", "-qm", "initial")
	if err := os.WriteFile(file, []byte("package main\nfunc value() int { return 2 }\n"), 0600); err != nil {
		t.Fatal(err)
	}
	run := func(req request) (response, error) {
		t.Helper()
		input, err := json.Marshal(req)
		if err != nil {
			t.Fatal(err)
		}
		c := exec.Command(os.Args[0], "-test.run=^TestEphemeralProcessHelper$")
		c.Env = append(os.Environ(), "HYAKKI_EPHEMERAL_TEST=1", "TMPDIR="+temp)
		c.Stdin = bytes.NewReader(input)
		output, err := c.CombinedOutput()
		if err != nil {
			return response{}, fmt.Errorf("%s: %w", output, err)
		}
		var result response
		if err := json.Unmarshal(output, &result); err != nil {
			t.Fatal(err)
		}
		return result, nil
	}
	key := strings.Repeat("b", 64)
	result, err := run(request{Root: root, Operation: "review-plan", ReviewStateKey: key})
	if err != nil {
		t.Fatal(err)
	}
	var plan review.Plan
	if err := json.Unmarshal(result.Result, &plan); err != nil {
		t.Fatal(err)
	}
	if plan.ReviewID == "" || len(plan.PrimaryUnits) == 0 {
		t.Fatalf("empty review plan: %s", result.Result)
	}
	unit := request{Root: root, Operation: "review-unit", Query: plan.ReviewID + "/" + plan.PrimaryUnits[0].UnitID, ReviewStateKey: key}
	report := review.Report{Schema: review.ReportSchemaV1, ReviewID: plan.ReviewID, PlanDigest: plan.PlanDigest, Base: plan.Scope.Base, Head: plan.Scope.Head, Recommendation: string(review.RecommendApprove), Findings: []review.Finding{}}
	for _, plannedUnit := range plan.PrimaryUnits {
		unit.Query = plan.ReviewID + "/" + plannedUnit.UnitID
		unitResult, err := run(unit)
		if err != nil {
			t.Fatalf("unit in second process: %v", err)
		}
		var packet review.UnitPacket
		if err := json.Unmarshal(unitResult.Result, &packet); err != nil {
			t.Fatal(err)
		}
		hunks := make([]string, 0, len(packet.Mandatory.Hunks))
		for _, hunk := range packet.Mandatory.Hunks {
			hunks = append(hunks, hunk.HunkID)
		}
		report.PrimaryReceipts = append(report.PrimaryReceipts, review.PrimaryReceipt{UnitID: plannedUnit.UnitID, AcknowledgedPrimaryHunkIDs: hunks, Reviewer: "test-reviewer"})
	}
	for _, audit := range plan.RequiredAudits {
		report.AuditReceipts = append(report.AuditReceipts, review.AuditReceipt{AuditID: audit.AuditID, AcknowledgedAuditTargetIDs: audit.TargetIDs, Reviewer: "test-reviewer"})
	}
	encodedReport, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	checked, err := run(request{Root: root, Operation: "review-check", Query: plan.ReviewID, Report: encodedReport, ReviewStateKey: key})
	if err != nil {
		t.Fatalf("check in another process: %v", err)
	}
	var verdict review.CheckResult
	if err := json.Unmarshal(checked.Result, &verdict); err != nil {
		t.Fatal(err)
	}
	if verdict.Status != review.CheckComplete {
		t.Fatalf("check did not complete: %+v", verdict)
	}
	untracked := filepath.Join(root, "new.go")
	if err := os.WriteFile(untracked, []byte("package main\nconst NewValue = 1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := run(unit); err == nil {
		t.Fatal("untracked workspace change did not invalidate unit")
	}
	checked, err = run(request{Root: root, Operation: "review-check", Query: plan.ReviewID, Report: encodedReport, ReviewStateKey: key})
	if err != nil {
		t.Fatalf("checking untracked workspace change: %v", err)
	}
	if err := json.Unmarshal(checked.Result, &verdict); err != nil {
		t.Fatal(err)
	}
	if verdict.Status != review.CheckStale {
		t.Fatalf("untracked workspace change verdict: %+v", verdict)
	}
	if err := os.Remove(untracked); err != nil {
		t.Fatal(err)
	}
	git("add", "main.go")
	git("commit", "-qm", "change")
	for _, scope := range []*reviewInput{{Commit: "HEAD"}, {Base: "HEAD~1", Head: "HEAD"}} {
		committed, err := run(request{Root: root, Operation: "review-plan", ReviewStateKey: key, Review: scope})
		if err != nil {
			t.Fatalf("commit or range plan: %v", err)
		}
		var scopedPlan review.Plan
		if err := json.Unmarshal(committed.Result, &scopedPlan); err != nil {
			t.Fatal(err)
		}
		if len(scopedPlan.PrimaryUnits) == 0 {
			t.Fatalf("empty commit or range plan: %s", committed.Result)
		}
		scopedReport := review.Report{Schema: review.ReportSchemaV1, ReviewID: scopedPlan.ReviewID, PlanDigest: scopedPlan.PlanDigest, Base: scopedPlan.Scope.Base, Head: scopedPlan.Scope.Head, Recommendation: string(review.RecommendApprove), Findings: []review.Finding{}}
		for _, planned := range scopedPlan.PrimaryUnits {
			unitResult, err := run(request{Root: root, Operation: "review-unit", Query: scopedPlan.ReviewID + "/" + planned.UnitID, ReviewStateKey: key})
			if err != nil {
				t.Fatalf("commit or range unit: %v", err)
			}
			var packet review.UnitPacket
			if err := json.Unmarshal(unitResult.Result, &packet); err != nil {
				t.Fatal(err)
			}
			hunks := make([]string, 0, len(packet.Mandatory.Hunks))
			for _, hunk := range packet.Mandatory.Hunks {
				hunks = append(hunks, hunk.HunkID)
			}
			scopedReport.PrimaryReceipts = append(scopedReport.PrimaryReceipts, review.PrimaryReceipt{UnitID: planned.UnitID, AcknowledgedPrimaryHunkIDs: hunks, Reviewer: "test-reviewer"})
		}
		for _, audit := range scopedPlan.RequiredAudits {
			scopedReport.AuditReceipts = append(scopedReport.AuditReceipts, review.AuditReceipt{AuditID: audit.AuditID, AcknowledgedAuditTargetIDs: audit.TargetIDs, Reviewer: "test-reviewer"})
		}
		payload, err := json.Marshal(scopedReport)
		if err != nil {
			t.Fatal(err)
		}
		check, err := run(request{Root: root, Operation: "review-check", Query: scopedPlan.ReviewID, Report: payload, ReviewStateKey: key})
		if err != nil {
			t.Fatalf("commit or range check: %v", err)
		}
		var verdict review.CheckResult
		if err := json.Unmarshal(check.Result, &verdict); err != nil {
			t.Fatal(err)
		}
		if verdict.Status != review.CheckComplete {
			t.Fatalf("commit or range verdict: %+v", verdict)
		}
	}
	unit.ReviewStateKey = strings.Repeat("c", 64)
	if _, err := run(unit); err == nil {
		t.Fatal("different state key accessed review")
	}
	unit.ReviewStateKey = key
	if err := os.WriteFile(file, []byte("package main\nfunc value() int { return 3 }\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := run(unit); err == nil {
		t.Fatal("stale review accepted after source changed")
	}
	checked, err = run(request{Root: root, Operation: "review-check", Query: plan.ReviewID, Report: encodedReport, ReviewStateKey: key})
	if err != nil {
		t.Fatalf("checking stale review: %v", err)
	}
	if err := json.Unmarshal(checked.Result, &verdict); err != nil {
		t.Fatal(err)
	}
	if verdict.Status != review.CheckStale {
		t.Fatalf("stale review check: %+v", verdict)
	}
	missingRoot := unit
	missingRoot.Root = filepath.Join(root, "missing")
	if _, err := run(missingRoot); err == nil {
		t.Fatal("review succeeded with missing workspace")
	}
	if _, err := run(request{Root: root, Operation: "review-cleanup", ReviewStateKey: key}); err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	if _, err := run(unit); err == nil {
		t.Fatal("review succeeded after its state was removed")
	}
}
