package browser

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestUnauthorizedActionsFailBeforeBackendOrProfile(t *testing.T) {
	root := t.TempDir()
	service, err := New(Config{Executable: filepath.Join(root, "missing-browser"), TempDir: filepath.Join(root, "missing-parent")})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	for _, kind := range []ActionKind{Click, Fill, Press} {
		_, err := service.Run(context.Background(), Request{URL: "https://8.8.8.8/", Actions: []Action{{Kind: kind, Selector: "#submit"}}})
		if !errors.Is(err, ErrUnauthorized) {
			t.Fatalf("%s: %v", kind, err)
		}
	}
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 0 {
		t.Fatalf("rejected actions created profile artifacts: %v %v", entries, err)
	}
}

func TestDiscoveryAndMissingBackendAreExplicit(t *testing.T) {
	root := t.TempDir()
	service, err := New(Config{Backend: Obscura, Executable: filepath.Join(root, "does-not-exist"), TempDir: root})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	cap := service.Capabilities()
	if cap.Available || cap.Validated || !strings.Contains(cap.Reason, "existing") {
		t.Fatalf("missing backend capability: %+v", cap)
	}
	_, err = service.Run(context.Background(), Request{URL: "https://8.8.8.8/"})
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("missing backend: %v", err)
	}
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 0 {
		t.Fatalf("missing backend left artifacts: %v %v", entries, err)
	}
	if err = service.Close(); err != nil {
		t.Fatal(err)
	}
	_, err = service.Run(context.Background(), Request{URL: "https://8.8.8.8/"})
	if !errors.Is(err, ErrClosed) {
		t.Fatalf("closed service: %v", err)
	}
}

func TestPrivateAndNonHTTPInputsFailWithoutLaunching(t *testing.T) {
	root := t.TempDir()
	service, err := New(Config{Executable: filepath.Join(root, "not-installed"), TempDir: root})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	for _, address := range []string{"http://127.0.0.1/", "http://169.254.169.254/", "http://[::ffff:127.0.0.1]/", "file:///etc/passwd", "javascript:alert(1)", "https://user:password@example.com/"} {
		_, err := service.Run(context.Background(), Request{URL: address})
		if err == nil || errors.Is(err, ErrUnavailable) {
			t.Errorf("URL %q reached backend: %v", address, err)
		}
	}
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 0 {
		t.Fatalf("invalid URLs created profiles: %v %v", entries, err)
	}
}

func TestQueuedOperationCancellationDoesNotLaunch(t *testing.T) {
	root := t.TempDir()
	service, err := New(Config{Executable: filepath.Join(root, "not-installed"), TempDir: root})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	service.slot <- struct{}{}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = service.Run(ctx, Request{URL: "https://8.8.8.8/"})
	<-service.slot
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("queued cancellation: %v", err)
	}
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 0 {
		t.Fatalf("canceled operation created artifacts: %v %v", entries, err)
	}
}

func TestActionsRejectUnusedFieldsAndUnboundedInputs(t *testing.T) {
	var limits Limits
	if err := normalizeLimits(&limits); err != nil {
		t.Fatal(err)
	}
	cases := []Action{
		{Kind: "evaluate", Value: "document.cookie"},
		{Kind: Fill, Selector: "#field", Value: strings.Repeat("x", 16385)},
		{Kind: Click, Selector: "#button", Value: "unused"},
		{Kind: Press, Selector: "#button", Key: "Control+Enter"},
		{Kind: WaitDelay, Delay: -time.Second},
		{Kind: WaitDelay, Delay: time.Hour},
		{Kind: WaitVisible, Selector: "#field", Key: "Enter"},
		{Kind: Fill, Selector: "\x00bad"},
		{Kind: Click},
	}
	for _, action := range cases {
		if err := validateRequest(Request{URL: "https://example.com/", Authorization: Authorization{AllowStateChanges: true}, Actions: []Action{action}}, limits); err == nil {
			t.Errorf("accepted invalid action %+v", action)
		}
	}
	if err := validateRequest(Request{URL: "https://example.com/", Actions: []Action{{Kind: WaitVisible, Selector: "#ready"}, {Kind: WaitDelay, Delay: time.Millisecond}}}, limits); err != nil {
		t.Fatal(err)
	}
}

func TestFillNeverAcceptsUploadOrNonTextControls(t *testing.T) {
	for _, target := range [][2]string{{"input", "file"}, {"input", "checkbox"}, {"input", "range"}, {"button", ""}, {"div", ""}} {
		if err := validateFillTarget(target[0], target[1]); !errors.Is(err, ErrUnsupported) {
			t.Fatalf("accepted fill target %v: %v", target, err)
		}
	}
	for _, target := range [][2]string{{"input", "text"}, {"input", "email"}, {"textarea", ""}} {
		if err := validateFillTarget(target[0], target[1]); err != nil {
			t.Fatalf("text fill %v: %v", target, err)
		}
	}
}

func TestObscuraReadyFileRejectsForeignProcessOrEndpoint(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ready.json")
	records := []map[string]any{
		{"pid": 7, "host": "0.0.0.0", "port": 9222, "websocket_path": "/devtools/browser"},
		{"pid": 8, "host": "127.0.0.1", "port": 9222, "websocket_path": "/devtools/browser"},
		{"pid": 7, "host": "127.0.0.1", "port": 0, "websocket_path": "/devtools/browser"},
		{"pid": 7, "host": "127.0.0.1", "port": 9222, "websocket_path": "/untrusted"},
	}
	for _, record := range records {
		data, _ := json.Marshal(record)
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := readObscuraReady(path, 7); err == nil {
			t.Fatalf("accepted ready record %s", data)
		}
	}
	data := []byte(`{"pid":7,"host":"127.0.0.1","port":9222,"websocket_path":"/devtools/browser"}`)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	endpoint, err := readObscuraReady(path, 7)
	if err != nil || endpoint != "ws://127.0.0.1:9222/devtools/browser" {
		t.Fatalf("ready endpoint %q: %v", endpoint, err)
	}
}

func TestObscuraEarlyExitAndCanceledReadinessReturn(t *testing.T) {
	path := filepath.Join(t.TempDir(), "absent-ready.json")
	exited := make(chan struct{})
	close(exited)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if _, err := awaitObscura(ctx, path, 7, exited); err == nil {
		t.Fatal("early process exit accepted")
	}
	// Readiness and cleanup must both be able to observe the process exit.
	select {
	case <-exited:
	default:
		t.Fatal("readiness consumed the cleanup notification")
	}
	canceled, stop := context.WithCancel(context.Background())
	stop()
	if _, err := awaitObscura(canceled, path, 7, make(chan struct{})); !errors.Is(err, context.Canceled) {
		t.Fatalf("readiness cancellation: %v", err)
	}
}

func TestChromiumEndpointRecordMustBeBoundedAndPrivate(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "DevToolsActivePort")
	for _, record := range []string{"0\n/devtools/browser/id", "65536\n/id", "-1\n/id", strings.Repeat("1", 4097)} {
		if err := os.WriteFile(path, []byte(record), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := chromiumControlPort(root); err == nil {
			t.Fatalf("accepted endpoint %q", clipText(record, 80))
		}
	}
	if err := os.WriteFile(path, []byte("39991\n/devtools/browser/id"), 0600); err != nil {
		t.Fatal(err)
	}
	port, err := chromiumControlPort(root)
	if err != nil || port != 39991 {
		t.Fatalf("private port %d: %v", port, err)
	}
}

func TestLaunchFailureRemovesPrivateProfile(t *testing.T) {
	root := t.TempDir()
	executable := filepath.Join(root, "invalid-browser")
	if err := os.WriteFile(executable, []byte("not an executable image"), 0700); err != nil {
		t.Fatal(err)
	}
	profiles := filepath.Join(root, "profiles")
	if err := os.Mkdir(profiles, 0700); err != nil {
		t.Fatal(err)
	}
	service, err := New(Config{Backend: Chromium, Executable: executable, TempDir: profiles, Limits: Limits{Timeout: time.Second}})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	if !service.Capabilities().Available {
		t.Fatal("fixture must pass executable discovery before failing native launch")
	}
	_, err = service.Run(context.Background(), Request{URL: "https://8.8.8.8/"})
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("native launch failure: %v", err)
	}
	entries, err := os.ReadDir(profiles)
	if err != nil || len(entries) != 0 {
		t.Fatalf("failed launch leaked profile artifacts: %v %v", entries, err)
	}
}
