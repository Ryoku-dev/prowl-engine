package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorkerImpactAndWIPSavingsCountCitedFilesOnce(t *testing.T) {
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
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-q")
	target := "export function save() {}\n"
	dependent := "import { save } from './target';\nsave();\n"
	write("target.ts", target)
	write("dependent.ts", dependent)
	git("add", ".")
	git("commit", "-qm", "initial")
	target += "// TODO: verify save\n"
	write("target.ts", target)
	dependent += "// TODO: verify caller\n"
	write("dependent.ts", dependent)

	var input, output bytes.Buffer
	enc := json.NewEncoder(&input)
	for _, operation := range []string{"impact", "wip"} {
		if err := enc.Encode(request{Root: root, State: state, Operation: operation, Query: "target.ts"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := serve(context.Background(), &input, &output); err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(&output)
	for _, operation := range []string{"impact", "wip"} {
		var reply workerResponse
		if err := dec.Decode(&reply); err != nil {
			t.Fatal(err)
		}
		if reply.Error != "" || !strings.Contains(string(reply.Result), `"dependent.ts"`) {
			t.Fatalf("%s did not cite the dependent: %s; %s", operation, reply.Result, reply.Error)
		}
		if operation == "wip" && strings.Count(string(reply.Result), `"dependent.ts"`) < 2 {
			t.Fatalf("wip did not include the dependent in both its own entry and impact: %s", reply.Result)
		}
		if want := int64(len(target) + len(dependent)); reply.Measurement.BaselineBytes != want {
			t.Errorf("%s baseline = %d, want %d; result %s", operation, reply.Measurement.BaselineBytes, want, reply.Result)
		}
		if reply.Measurement.AnswerBytes != int64(len(reply.Result)) {
			t.Errorf("%s answer bytes = %d, want %d", operation, reply.Measurement.AnswerBytes, len(reply.Result))
		}
	}
}
