package index

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/neur0map/prowl/internal/store"
)

func TestInjectedBuildIdentity(t *testing.T) {
	want := os.Getenv("PROWL_EXPECT_BUILD_ID")
	if want == "" {
		t.Skip("linker identity is only checked in the stamped build test")
	}
	if got := Version(); got != "build-"+want {
		t.Fatalf("linker-stamped worker identity = %q, want build-%s", got, want)
	}
}

func TestPlatformIndexVersionUsesBuildIdentityOrProcessFallback(t *testing.T) {
	for _, platform := range []string{"darwin", "windows"} {
		t.Run(platform, func(t *testing.T) {
			read := func(string) (string, error) { return "replacement-binary", nil }
			if got := platformIndexVersion(platform, "original-build", "old-process", read); got != "build-original-build" {
				t.Fatalf("installed binary replacement changed build identity: %q", got)
			}
			first := platformIndexVersion(platform, "", "old-process", read)
			second := platformIndexVersion(platform, "", "new-process", read)
			if first == second || first == "replacement-binary" {
				t.Fatalf("unstamped builds reused an unsafe identity: %q / %q", first, second)
			}
		})
	}
	got := platformIndexVersion("linux", "", "process", func(path string) (string, error) {
		if path != "/proc/self/exe" {
			t.Fatalf("unexpected path %q", path)
		}
		return "running-binary", nil
	})
	if got != "running-binary" {
		t.Fatalf("Linux identity: %q", got)
	}
}

func TestRunningBinaryVersionAfterReplacement(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux exposes the running executable through procfs")
	}
	if os.Getenv("PROWL_VERSION_TEST_CHILD") == "1" {
		fmt.Println("ready")
		if _, err := bufio.NewReader(os.Stdin).ReadString('\n'); err != nil {
			os.Exit(2)
		}
		fmt.Println(Version())
		return
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	source, err := os.Open(exe)
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	installed := filepath.Join(t.TempDir(), "worker")
	copyFile, err := os.OpenFile(installed, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o700)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(copyFile, source); err != nil {
		copyFile.Close()
		t.Fatal(err)
	}
	if err := copyFile.Close(); err != nil {
		t.Fatal(err)
	}
	want, err := binaryIndexVersion(installed)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(installed, "-test.run=^TestRunningBinaryVersionAfterReplacement$")
	cmd.Env = append(os.Environ(), "PROWL_VERSION_TEST_CHILD=1")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	waited := false
	t.Cleanup(func() {
		if !waited {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})
	reader := bufio.NewReader(stdout)
	if line, err := reader.ReadString('\n'); err != nil || strings.TrimSpace(line) != "ready" {
		t.Fatalf("child readiness: %q, %v", line, err)
	}
	replacement := installed + ".new"
	if err := os.WriteFile(replacement, []byte("replacement executable"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(replacement, installed); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(stdin, "continue\n"); err != nil {
		t.Fatal(err)
	}
	if line, err := reader.ReadString('\n'); err != nil || strings.TrimSpace(line) != want {
		t.Fatalf("running binary version after replacement: %q, %v; want %q", line, err, want)
	}
	err = cmd.Wait()
	waited = true
	if err != nil {
		t.Fatal(err)
	}
}

func TestBinaryIndexVersionDistinguishesSameTimestampUpgrades(t *testing.T) {
	dir := t.TempDir()
	first, second := filepath.Join(dir, "first"), filepath.Join(dir, "second")
	for name, contents := range map[string]string{first: "old engine", second: "new engine"} {
		if err := os.WriteFile(name, []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
		stamp := time.Unix(123456789, 0)
		if err := os.Chtimes(name, stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}
	a, err := binaryIndexVersion(first)
	if err != nil {
		t.Fatal(err)
	}
	b, err := binaryIndexVersion(second)
	if err != nil {
		t.Fatal(err)
	}
	if a == b {
		t.Fatalf("distinct binaries with equal timestamps share index version %q", a)
	}
}

// A binary upgrade (changed index version) must force a full re-parse, so extractor
// and resolver fixes take effect instead of incremental hashing skipping unchanged
// files and serving stale data.
func TestVersionChangeForcesReindex(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.lua"), []byte("local x = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := store.Open(filepath.Join(t.TempDir(), "i.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	if _, err := Index(s, dir, nil); err != nil {
		t.Fatal(err)
	}
	// Same version, unchanged file: skipped.
	if sum, _ := Index(s, dir, nil); sum.Parsed != 0 || sum.Skipped != 1 {
		t.Fatalf("same version: parsed=%d skipped=%d, want 0/1", sum.Parsed, sum.Skipped)
	}
	// Simulate an upgrade: stored version no longer matches the binary's.
	if err := s.SetMeta("index_version", "older-build"); err != nil {
		t.Fatal(err)
	}
	if sum, _ := Index(s, dir, nil); sum.Parsed != 1 || sum.Skipped != 0 {
		t.Fatalf("version change should force reparse: parsed=%d skipped=%d, want 1/0", sum.Parsed, sum.Skipped)
	}
}

func TestWorkerUpgradeIndexesExistingJavaRecordComponents(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "Point.java"), []byte("record Point(int x, int... samples) {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s := openStore(t)
	if _, err := Index(s, dir, nil); err != nil {
		t.Fatal(err)
	}
	fileID, err := s.FileID("Point.java")
	if err != nil {
		t.Fatal(err)
	}
	// Simulate the old extractor's incomplete graph while keeping its file hash.
	if err := s.ReplaceFileGraph(fileID, nil, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	if sum, err := Index(s, dir, nil); err != nil || sum.Skipped != 1 {
		t.Fatalf("unchanged worker should skip file: %+v, %v", sum, err)
	}
	if hits, err := s.SymbolsByName("x", 10); err != nil || len(hits) != 0 {
		t.Fatalf("expected old graph without component: %+v, %v", hits, err)
	}
	if err := s.SetMeta("index_version", "older-build"); err != nil {
		t.Fatal(err)
	}
	if sum, err := Index(s, dir, nil); err != nil || sum.Parsed != 1 || sum.Skipped != 0 {
		t.Fatalf("upgraded worker should reparse file: %+v, %v", sum, err)
	}
	for _, name := range []string{"x", "samples"} {
		if hits, err := s.SymbolsByOwnerAndName("Point", name, ".", 10); err != nil || len(hits) != 1 {
			t.Errorf("component %s after upgrade: %+v, %v", name, hits, err)
		}
	}
}
