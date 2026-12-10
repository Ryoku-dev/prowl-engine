package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/neur0map/prowl/internal/query"
)

func TestEphemeralProcessHelper(t *testing.T) {
	if os.Getenv("HYAKKI_EPHEMERAL_TEST") != "1" {
		return
	}
	var req request
	if err := json.NewDecoder(os.Stdin).Decode(&req); err != nil {
		os.Exit(2)
	}
	result, err := runEphemeral(context.Background(), req)
	if err != nil {
		if os.IsPermission(err) {
			_, _ = os.Stderr.WriteString("access denied\n")
		} else {
			_, _ = os.Stderr.WriteString(err.Error() + "\n")
		}
		os.Exit(1)
	}
	if err := json.NewEncoder(os.Stdout).Encode(result); err != nil {
		os.Exit(2)
	}
	os.Exit(0)
}

func TestEphemeralReferencePagesAcrossProcesses(t *testing.T) {
	root := t.TempDir()
	temp := t.TempDir()
	path := filepath.Join(root, "source.ts")
	if err := os.WriteFile(path, []byte("export function Lantern() {}\nfunction one() { Lantern(); }\nfunction two() { Lantern(); }\nfunction three() { Lantern(); }\n"), 0600); err != nil {
		t.Fatal(err)
	}
	run := func(req request) (query.Usages, error) {
		t.Helper()
		encoded, err := json.Marshal(req)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestEphemeralProcessHelper$")
		cmd.Env = append(os.Environ(), "HYAKKI_EPHEMERAL_TEST=1", "TMPDIR="+temp)
		cmd.Stdin = bytes.NewReader(encoded)
		output, err := cmd.CombinedOutput()
		if err != nil {
			return query.Usages{}, fmt.Errorf("%s: %w", output, err)
		}
		var result struct {
			Result query.Usages `json:"result"`
		}
		if err := json.Unmarshal(output, &result); err != nil {
			t.Fatal(err)
		}
		return result.Result, nil
	}
	key := strings.Repeat("ab", 32)
	base := request{Root: root, Operation: "references", Query: "Lantern", ReferenceLimit: 1, EphemeralCursorKey: key}
	first, err := run(base)
	if err != nil || first.NextCursor == "" || first.NextOffset == nil || len(first.CallSites) != 1 {
		t.Fatalf("first page: %+v %v", first, err)
	}
	cursorReq := base
	cursorReq.ReferenceCursor = first.NextCursor
	second, err := run(cursorReq)
	if err != nil || len(second.CallSites) != 1 || second.CallSites[0].Line == first.CallSites[0].Line {
		t.Fatalf("second page: %+v %v", second, err)
	}
	offsetReq := base
	offsetReq.ReferenceOffset, offsetReq.ReferenceGeneration = *first.NextOffset, first.Generation
	offset, err := run(offsetReq)
	if err != nil || len(offset.CallSites) != 1 || offset.CallSites[0] != second.CallSites[0] {
		t.Fatalf("offset page: %+v vs %+v, %v", offset, second, err)
	}
	wrongKey := cursorReq
	wrongKey.EphemeralCursorKey = strings.Repeat("cd", 32)
	if _, err := run(wrongKey); err == nil {
		t.Fatal("cursor accepted with wrong secret")
	}
	missingKey := base
	missingKey.EphemeralCursorKey = ""
	if _, err := run(missingKey); err == nil {
		t.Fatal("references accepted without a caller-managed key")
	}
	if err := os.WriteFile(path, []byte("export function Lantern() {}\nfunction changed() { Lantern(); }\n"), 0600); err != nil {
		t.Fatal(err)
	}
	stale, err := run(cursorReq)
	if err != nil || !stale.Stale || len(stale.CallSites) != 0 {
		t.Fatalf("changed snapshot: %+v %v", stale, err)
	}
	if entries, err := os.ReadDir(temp); err != nil || len(entries) != 0 {
		t.Fatalf("reference queries created temporary files: %v, %v", entries, err)
	}
}

func TestEphemeralWorkerProcessKeepsIndexInMemory(t *testing.T) {
	root, temp, oldState := t.TempDir(), t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(oldState, "sentinel"), []byte("unchanged"), 0o600); err != nil {
		t.Fatal(err)
	}
	source := append([]byte("export const PublicLantern = 1;\n"), bytes.Repeat([]byte("// filler context for savings verification\n"), 100)...)
	if err := os.WriteFile(filepath.Join(root, "source.ts"), source, 0o600); err != nil {
		t.Fatal(err)
	}
	run := func(req request) ([]byte, error) {
		t.Helper()
		encoded, err := json.Marshal(req)
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(os.Args[0], "-test.run=^TestEphemeralProcessHelper$")
		cmd.Env = append(os.Environ(), "HYAKKI_EPHEMERAL_TEST=1", "TMPDIR="+temp)
		cmd.Stdin = bytes.NewReader(encoded)
		return cmd.CombinedOutput()
	}
	output, err := run(request{Root: root, State: oldState, Operation: "find", Query: "PublicLantern"})
	if err != nil || !bytes.Contains(output, []byte("PublicLantern")) {
		t.Fatalf("ephemeral find failed: %s, %v", output, err)
	}
	var answer response
	if err := json.Unmarshal(output, &answer); err != nil {
		t.Fatal(err)
	}
	if answer.Measurement.Queries != 1 || answer.Measurement.BaselineBytes != int64(len(source)) || answer.Measurement.AnswerBytes != int64(len(answer.Result)) {
		t.Fatalf("ephemeral measurement = %+v, want file bytes %d and answer bytes %d", answer.Measurement, len(source), len(answer.Result))
	}
	output, err = run(request{Root: root, Operation: "search", Query: "PublicLantern"})
	if err != nil || !bytes.Contains(output, []byte("source.ts")) {
		t.Fatalf("ephemeral semantic search failed: %s, %v", output, err)
	}
	output, err = run(request{Root: root, Operation: "context", Query: "Where is PublicLantern declared?"})
	if err != nil || !bytes.Contains(output, []byte("source.ts")) || !bytes.Contains(output, []byte("PublicLantern")) {
		t.Fatalf("ephemeral context did not include source evidence: %s, %v", output, err)
	}
	output, err = run(request{Root: root, Operation: "status"})
	if err != nil {
		t.Fatalf("ephemeral status failed: %s, %v", output, err)
	}
	var status struct {
		Result struct {
			AIEnabled bool `json:"ai_enabled"`
			Semantic  struct {
				Embedded int  `json:"embedded"`
				Complete bool `json:"complete"`
			} `json:"semantic"`
		} `json:"result"`
	}
	if err := json.Unmarshal(output, &status); err != nil || !status.Result.AIEnabled || !status.Result.Semantic.Complete || status.Result.Semantic.Embedded < 1 {
		t.Fatalf("Code Potion did not index the source: %s, %v", output, err)
	}
	if entries, err := os.ReadDir(temp); err != nil || len(entries) != 0 {
		t.Fatalf("ephemeral worker left temporary artifacts: %v, %v", entries, err)
	}
	if entries, err := os.ReadDir(root); err != nil || len(entries) != 1 || entries[0].Name() != "source.ts" {
		t.Fatalf("ephemeral worker wrote to project: %v, %v", entries, err)
	}
	if entries, err := os.ReadDir(oldState); err != nil || len(entries) != 1 || entries[0].Name() != "sentinel" {
		t.Fatalf("ephemeral worker touched persistent state: %v, %v", entries, err)
	}
	output, err = run(request{Root: root, Operation: "review-plan"})
	if err == nil || !bytes.Contains(output, []byte("sandbox review state unavailable")) {
		t.Fatalf("review should fail closed without a review state key: %s, %v", output, err)
	}
	if runtime.GOOS != "windows" && os.Geteuid() != 0 {
		private := filepath.Join(root, "private")
		if err := os.Mkdir(private, 0); err != nil {
			t.Fatal(err)
		}
		defer os.Chmod(private, 0o700)
		output, err = run(request{Root: root, Operation: "find", Query: "PublicLantern"})
		if err == nil || !bytes.Contains(output, []byte("access denied")) || bytes.Contains(output, []byte("PublicLantern")) {
			t.Fatalf("unreadable directory did not fail closed: %s, %v", output, err)
		}
	}
}

func TestEphemeralKnowledgeLint(t *testing.T) {
	root := t.TempDir()
	empty, err := runEphemeral(context.Background(), request{Root: root, Operation: "knowledge-lint"})
	if err != nil || string(empty.Result) != "[]" {
		t.Fatalf("empty: %s %v", empty.Result, err)
	}
	bundle := filepath.Join(root, ".prowl", "knowledge")
	if err := os.MkdirAll(bundle, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bundle, "broken.md"), []byte("---\ntitle: [broken\n---\n"), 0600); err != nil {
		t.Fatal(err)
	}
	result, err := runEphemeral(context.Background(), request{Root: root, Operation: "knowledge-lint"})
	if err != nil || !bytes.Contains(result.Result, []byte("knowledge.invalid_document")) || !bytes.Contains(result.Result, []byte("project-local")) {
		t.Fatalf("lint: %s %v", result.Result, err)
	}
}
