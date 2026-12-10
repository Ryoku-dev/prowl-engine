package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestWorkerRejectsStaleIndexWhenDirectoryBecomesUnreadable(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("requires Unix permissions without root privileges")
	}
	root, state := t.TempDir(), t.TempDir()
	private := filepath.Join(root, "private")
	if err := os.Mkdir(private, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "public.ts"), []byte("export const PublicLantern = 1;\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(private, "secret.ts"), []byte("export const HiddenOrchid = 1;\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	w := newWorker()
	defer w.close()
	req := request{Root: root, State: state, Operation: "find", Query: "HiddenOrchid"}
	initial, err := w.query(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(initial.Result, []byte("HiddenOrchid")) {
		t.Fatalf("secret was not indexed initially: %s", initial.Result)
	}
	if err := os.Chmod(private, 0); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(private, 0o700)
	if _, err := w.query(context.Background(), req); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("expected permission error instead of stale indexed result, got %v", err)
	}
	req.Query = "PublicLantern"
	if _, err := w.query(context.Background(), req); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("expected incomplete project coverage to fail closed, got %v", err)
	}
	reopened := newWorker()
	defer reopened.close()
	req.Query = "HiddenOrchid"
	if _, err := reopened.query(context.Background(), req); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("expected a new worker to reject the previously indexed secret, got %v", err)
	}
	if err := os.Chmod(private, 0o700); err != nil {
		t.Fatal(err)
	}
	req.Query = "PublicLantern"
	if result, err := w.query(context.Background(), req); err != nil || !bytes.Contains(result.Result, []byte("PublicLantern")) {
		t.Fatalf("expected search to recover after permissions are restored: result=%s, err=%v", result.Result, err)
	}
}

func TestWorkerReportsSanitizedPermissionFailure(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("requires Unix permissions without root privileges")
	}
	root, state := t.TempDir(), t.TempDir()
	private := filepath.Join(root, "sensitive-private-directory")
	if err := os.Mkdir(private, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(private, 0); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(private, 0o700)
	input, err := json.Marshal(request{Root: root, State: state, Operation: "find", Query: "x"})
	if err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	if err := serve(context.Background(), bytes.NewReader(input), &output); err != nil {
		t.Fatal(err)
	}
	var reply workerResponse
	if err := json.Unmarshal(output.Bytes(), &reply); err != nil {
		t.Fatal(err)
	}
	if reply.ErrorCode != "access_denied" || reply.Error != "access denied" || len(reply.Result) != 0 {
		t.Fatalf("unexpected reply: %s", output.Bytes())
	}
	if bytes.Contains(output.Bytes(), []byte(private)) || bytes.Contains(output.Bytes(), []byte("sensitive-private-directory")) {
		t.Fatalf("worker exposed the inaccessible path: %s", output.Bytes())
	}
}

func TestWorkerStreamDoesNotReturnCachedSymbolsAfterAccessRevoked(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("requires Unix permissions without root privileges")
	}
	root, state := t.TempDir(), t.TempDir()
	private := filepath.Join(root, "restricted")
	if err := os.Mkdir(private, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(private, "secret.ts"), []byte("export const HiddenOrchid = 1;\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	input, requests := io.Pipe()
	responses, output := io.Pipe()
	done := make(chan error, 1)
	go func() {
		err := serve(context.Background(), input, output)
		_ = output.CloseWithError(err)
		done <- err
	}()
	defer input.Close()
	defer requests.Close()
	defer responses.Close()
	defer os.Chmod(private, 0o700)
	encoder, decoder := json.NewEncoder(requests), json.NewDecoder(responses)
	req := request{Root: root, State: state, Operation: "find", Query: "HiddenOrchid"}
	if err := encoder.Encode(req); err != nil {
		t.Fatal(err)
	}
	var first workerResponse
	if err := decoder.Decode(&first); err != nil || !bytes.Contains(first.Result, []byte("HiddenOrchid")) {
		t.Fatalf("initial query did not index the secret: result=%s, err=%v", first.Result, err)
	}
	if err := os.Chmod(private, 0); err != nil {
		t.Fatal(err)
	}
	if err := encoder.Encode(req); err != nil {
		t.Fatal(err)
	}
	var second workerResponse
	if err := decoder.Decode(&second); err != nil {
		t.Fatal(err)
	}
	if second.ErrorCode != "access_denied" || second.Error != "access denied" || len(second.Result) != 0 {
		t.Fatalf("unexpected response after revocation: %+v", second)
	}
	if err := requests.Close(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
