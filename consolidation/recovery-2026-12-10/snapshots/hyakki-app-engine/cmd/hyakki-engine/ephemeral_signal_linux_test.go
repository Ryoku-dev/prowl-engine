//go:build linux

package main

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestEphemeralSignalReapsGit(t *testing.T) {
	if os.Getenv("PROWL_TEST_SIGNAL_HELPER") == "1" {
		os.Args = []string{"hyakki-engine", "--ephemeral"}
		main()
		os.Exit(0)
	}
	dir := t.TempDir()
	root := filepath.Join(dir, "project")
	if err := os.MkdirAll(filepath.Join(root, ".git"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "a.go"), []byte("package p\nfunc Example() {}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	fakebin := filepath.Join(dir, "bin")
	if err := os.Mkdir(fakebin, 0700); err != nil {
		t.Fatal(err)
	}
	fifo := filepath.Join(dir, "ready")
	if err := syscall.Mkfifo(fifo, 0600); err != nil {
		t.Fatal(err)
	}
	reader, err := os.OpenFile(fifo, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	script := "#!/bin/sh\nprintf '%s\\n' \"$$\" > \"$PROWL_TEST_READY\"\nexec /bin/sleep 300\n"
	if err := os.WriteFile(filepath.Join(fakebin, "git"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestEphemeralSignalReapsGit$")
	cmd.Env = append(os.Environ(), "PROWL_TEST_SIGNAL_HELPER=1", "PROWL_TEST_READY="+fifo, "PATH="+fakebin)
	cmd.Stdin = strings.NewReader(fmt.Sprintf(`{"root":%q,"operation":"changed"}`, root))
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _, _ = cmd.Process.Wait() }()
	ready := make(chan string, 1)
	go func() { line, _ := bufio.NewReader(reader).ReadString('\n'); ready <- strings.TrimSpace(line) }()
	var child int
	select {
	case line := <-ready:
		child, err = strconv.Atoi(line)
		if err != nil {
			t.Fatalf("git pid %q: %v; worker stderr %s", line, err, stderr.String())
		}
	case <-time.After(45 * time.Second):
		t.Fatal("git child did not start")
	}
	defer func() {
		if child > 0 {
			_ = syscall.Kill(child, syscall.SIGKILL)
		}
	}()
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	if err := syscall.Kill(child, 0); err != syscall.ESRCH {
		t.Fatalf("git child %d survived worker interruption: %v", child, err)
	}
	child = 0
}
