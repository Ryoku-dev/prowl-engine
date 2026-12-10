package application

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/neur0map/prowl/internal/store"
)

func TestManagedRefreshRecoversAfterProcessKill(t *testing.T) {
	if os.Getenv("PROWL_CRASH_TEST_CHILD") == "1" {
		root, state := os.Getenv("PROWL_CRASH_TEST_ROOT"), os.Getenv("PROWL_CRASH_TEST_STATE")
		p, err := OpenManagedProject(context.Background(), root, state)
		if err != nil {
			t.Fatal(err)
		}
		defer p.Close()
		fmt.Println("READY")
		input := bufio.NewReader(os.Stdin)
		if _, err := input.ReadString('\n'); err != nil {
			t.Fatal(err)
		}
		p.afterIndex = func() { fmt.Println("INDEXED"); _, _ = input.ReadString('\n') }
		if _, err := p.Refresh(context.Background()); err != nil {
			t.Fatal(err)
		}
		return
	}
	if runtime.GOOS == "windows" {
		t.Skip("requires Unix process termination")
	}
	isolateApplicationBrain(t)
	root, state := t.TempDir(), t.TempDir()
	file := filepath.Join(root, "sample.go")
	if err := os.WriteFile(file, []byte("package sample\nfunc OldBeacon() {}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestManagedRefreshRecoversAfterProcessKill$")
	cmd.Env = append(os.Environ(), "PROWL_CRASH_TEST_CHILD=1", "PROWL_CRASH_TEST_ROOT="+root, "PROWL_CRASH_TEST_STATE="+state)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	reader := bufio.NewReader(stdout)
	read := func(want string) {
		t.Helper()
		line, err := reader.ReadString('\n')
		if err != nil || line != want+"\n" {
			t.Fatalf("child output = %q, %v; want %s", line, err, want)
		}
	}
	read("READY")
	if err := os.WriteFile(file, []byte("package sample\nfunc NewBeacon() {}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := fmt.Fprintln(stdin, "refresh"); err != nil {
		t.Fatal(err)
	}
	read("INDEXED")
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	db, err := store.Open(filepath.Join(state, "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	old, err := db.SymbolsByName("OldBeacon", 1)
	if err != nil || len(old) != 1 {
		t.Fatalf("previous generation after kill = %+v, %v", old, err)
	}
	partial, err := db.SymbolsByName("NewBeacon", 1)
	if err != nil || len(partial) != 0 {
		t.Fatalf("uncommitted generation visible after kill = %+v, %v", partial, err)
	}
	if err := db.RequirePublishedGeneration(); err != nil {
		t.Fatalf("previous generation not published after rollback: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	p, err := OpenManagedProject(ctx, root, state)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	hits, err := p.Query.FindSymbol("NewBeacon")
	if err != nil || len(hits) != 1 || hits[0].Name != "NewBeacon" {
		t.Fatalf("new symbol = %+v, %v", hits, err)
	}
	hits, err = p.Query.FindSymbol("OldBeacon")
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range hits {
		if h.Name == "OldBeacon" {
			t.Fatalf("stale symbol after recovery: %+v", hits)
		}
	}
}
