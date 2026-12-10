package workspace

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestManagedConcurrentProcessClaim(t *testing.T) {
	if root := os.Getenv("PROWL_TEST_CLAIM_ROOT"); root != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		w, err := LocateContext(ctx, root)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		fmt.Fprintln(os.Stdout, w.ProjectID+":"+w.WorktreeID)
		os.Exit(0)
	}
	isolateBrain(t)
	root := t.TempDir()
	gitFixture(t, root)
	const n = 4
	commands := make([]*exec.Cmd, n)
	outputs := make([]bytes.Buffer, n)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for i := range n {
		commands[i] = exec.CommandContext(ctx, os.Args[0], "-test.run=^TestManagedConcurrentProcessClaim$")
		commands[i].Env = append(os.Environ(), "PROWL_TEST_CLAIM_ROOT="+root)
		commands[i].Stdout = &outputs[i]
		commands[i].Stderr = &outputs[i]
		if err := commands[i].Start(); err != nil {
			t.Fatal(err)
		}
	}
	for i, command := range commands {
		if err := command.Wait(); err != nil {
			t.Fatalf("claim child: %v\n%s", err, outputs[i].String())
		}
	}
	first := strings.TrimSpace(outputs[0].String())
	for i := range n {
		if got := strings.TrimSpace(outputs[i].String()); got != first {
			t.Fatalf("cross-process identity split: %q != %q", got, first)
		}
	}
	projects, err := ProjectsContext(context.Background())
	if err != nil || len(projects) != 1 {
		t.Fatalf("concurrent catalog = %+v %v", projects, err)
	}
}
