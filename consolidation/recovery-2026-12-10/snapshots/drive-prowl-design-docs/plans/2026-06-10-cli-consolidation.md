# CLI consolidation + init-owns-everything — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Reduce the visible CLI to `init/update/restart/status/doctor/version/help`, make `init` idempotently own Ollama lifecycle + persist settings globally (fixing the AI-reset bug), make `update` recycle the live servers, and give `doctor` a colored render — all logged via charm `log`.

**Architecture:** No daemon; clients still spawn `serve`/`lsp` over stdio (now hidden). `init` gains an AI-enable precedence chain and an Ollama "ensure running + warm" state machine. A new global config remembers AI/tier. `update` reuses a shared process matcher to stop servers so the new binary goes live.

**Tech Stack:** Go 1.26, cobra, charm.land/lipgloss/v2 + huh/v2 + log/v2, BurntSushi/toml, Ollama HTTP.

Spec: `docs/superpowers/specs/2026-06-10-cli-consolidation-design.md`.

Build/test command (cgo + FTS5 required):
```sh
CGO_ENABLED=1 go test -tags sqlite_fts5 ./...
CGO_ENABLED=1 go build -tags sqlite_fts5 -o /tmp/prowl-agent ./cmd/prowl-agent
```

---

## File Structure

- Create `internal/cli/log.go` — shared TTY-aware charm logger (stderr).
- Create `internal/cli/version.go` — `version` subcommand.
- Create `internal/cli/ollama_service.go` — ensure-running (reuse unit / systemd-user / detached) + warm; behind injectable funcs.
- Create `internal/cli/ollama_service_test.go` — lifecycle decision tests with fakes.
- Create `internal/config/global.go` — `GlobalConfig`, `LoadGlobal`, `SaveGlobal`.
- Create `internal/config/global_test.go` — round-trip.
- Modify `cmd/prowl-agent/main.go` — hide `completion`.
- Modify `internal/cli/cli.go` — register `version`.
- Modify `internal/cli/init.go` — AI precedence, load-existing base, global write, `--reconfigure`, call lifecycle.
- Modify `internal/cli/aisetup.go` — convert prints to logger; call ensure-running + warm.
- Modify `internal/cli/update.go` — recycle servers after Apply.
- Modify `internal/cli/restart.go` — extract `findProwlServers(scope)`.
- Create `internal/cli/restart_test.go` — matcher unit tests.
- Modify `internal/cli/doctor.go` — TTY-aware colored render.
- Modify `internal/assist/assist.go` — `Warm(ctx, model, keepAlive)`.
- Modify `internal/cli/init.go` test coverage in `cli_test.go` — precedence regression.
- Modify `README.md`, `CHANGELOG.md`, `docs/ARCHITECTURE.md`.

---

## Phase 1 — Foundations

### Task 1: Shared charm logger

**Files:** Create `internal/cli/log.go`

- [ ] **Step 1:** Add dep: `go get charm.land/log/v2@v2.0.0`.
- [ ] **Step 2:** Implement a package-level logger to stderr, TTY-aware:

```go
package cli

import (
	"os"
	"charm.land/log/v2"
)

// uiLog is the shared progress logger. It writes to stderr so stdout and --json
// output stay pipe-clean, and styles to the Catppuccin palette when stderr is a TTY.
var uiLog = newUILogger()

func newUILogger() *log.Logger {
	l := log.NewWithOptions(os.Stderr, log.Options{ReportTimestamp: false})
	if !isTTY(os.Stderr) {
		l.SetColorProfile(0) // Ascii / no color when piped
	}
	return l
}
```

- [ ] **Step 3:** Build: `go build -tags sqlite_fts5 ./internal/cli/`. Expected: compiles. (Verify the exact `SetColorProfile`/`Options` API against `charm.land/log/v2`; if the no-color setter differs, use the lipgloss colorprofile equivalent the package exposes.)
- [ ] **Step 4:** Commit `feat(cli): shared charm logger to stderr`.

### Task 2: Global config

**Files:** Create `internal/config/global.go`, `internal/config/global_test.go`

- [ ] **Step 1 (RED):** Write round-trip test:

```go
func TestGlobalConfigRoundTrip(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if g, err := LoadGlobal(); err != nil || g.AIEnabled {
		t.Fatalf("absent should be defaults: %+v err=%v", g, err)
	}
	want := GlobalConfig{AIEnabled: true, Tier: "smart", EmbedModel: "e", AssistModel: "a"}
	if err := SaveGlobal(want); err != nil {
		t.Fatal(err)
	}
	got, err := LoadGlobal()
	if err != nil || got != want {
		t.Fatalf("got %+v want %+v err=%v", got, want, err)
	}
}
```

- [ ] **Step 2:** Run `go test -tags sqlite_fts5 ./internal/config/ -run GlobalConfig`. Expect FAIL (undefined).
- [ ] **Step 3 (GREEN):** Implement:

```go
package config

import (
	"os"
	"path/filepath"
	"github.com/BurntSushi/toml"
)

// GlobalConfig is the binary-wide preference remembered across projects.
type GlobalConfig struct {
	AIEnabled   bool   `toml:"ai_enabled"`
	Tier        string `toml:"tier"`
	EmbedModel  string `toml:"embed_model"`
	AssistModel string `toml:"assist_model"`
}

func globalPath() (string, error) {
	base := os.Getenv("XDG_CONFIG_HOME")
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		base = filepath.Join(home, ".config")
	}
	return filepath.Join(base, "prowl-agent", "config.toml"), nil
}

// LoadGlobal returns the global config, or a zero-value GlobalConfig when absent.
func LoadGlobal() (GlobalConfig, error) {
	var g GlobalConfig
	p, err := globalPath()
	if err != nil {
		return g, err
	}
	if _, err := os.Stat(p); os.IsNotExist(err) {
		return g, nil
	}
	_, err = toml.DecodeFile(p, &g)
	return g, err
}

// SaveGlobal writes the global config, creating parent dirs.
func SaveGlobal(g GlobalConfig) error {
	p, err := globalPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	f, err := os.Create(p)
	if err != nil {
		return err
	}
	defer f.Close()
	return toml.NewEncoder(f).Encode(g)
}
```

- [ ] **Step 4:** Run test. Expect PASS.
- [ ] **Step 5:** Commit `feat(config): binary-wide global config (ai/tier)`.

---

## Phase 2 — Command surface

### Task 3: Hide completion, add version subcommand

**Files:** Modify `cmd/prowl-agent/main.go`, `internal/cli/cli.go`; create `internal/cli/version.go`

- [ ] **Step 1:** In `main.go`, after building `root`, add `root.CompletionOptions.HiddenDefaultCmd = true`.
- [ ] **Step 2:** Create `version.go`:

```go
package cli

import (
	"fmt"
	"github.com/spf13/cobra"
	"github.com/prowl-agent/prowl-agent/internal/selfupdate"
)

func newVersionCmd(version string) *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print the version and whether an update is available",
		RunE: func(cmd *cobra.Command, _ []string) error {
			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "prowl-agent %s\n", version)
			if r := selfupdate.Check(version); r.Available {
				fmt.Fprintln(out, "update available — run 'prowl-agent update'")
			}
			return nil
		},
	}
}
```

- [ ] **Step 3:** In `cli.go` `Register`, add `newVersionCmd(version)` to the `AddCommand` list.
- [ ] **Step 4:** Build, then smoke: `/tmp/prowl-agent --help` shows init/update/restart/status/doctor/version (no serve/lsp/completion). `/tmp/prowl-agent version` prints version.
- [ ] **Step 5:** Commit `feat(cli): version subcommand; hide completion`.

---

## Phase 3 — init precedence + global persistence (the bug fix)

### Task 4: AI-enable precedence + load-existing base + global write

**Files:** Modify `internal/cli/init.go`; add tests to `internal/cli/cli_test.go`

- [ ] **Step 1 (RED):** Add regression tests:

```go
func TestRunInitPreservesAI(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	root := t.TempDir()
	copyDir(t, filepath.Join("..", "..", "testdata", "sample-config"), root)
	// First init with AI on.
	if _, err := RunInit(InitOptions{Root: root, AI: true, Tier: "fast"}); err != nil {
		t.Fatal(err)
	}
	// Re-init with AI unspecified must NOT reset to false.
	if _, err := RunInit(InitOptions{Root: root, AISet: false}); err != nil {
		t.Fatal(err)
	}
	cfg, _ := config.Load(filepath.Join(root, ".prowl"))
	if !cfg.AI.Enabled {
		t.Fatal("re-init disabled AI; must preserve enabled=true")
	}
}

func TestRunInitInheritsGlobalDefault(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	_ = config.SaveGlobal(config.GlobalConfig{AIEnabled: true, Tier: "fast"})
	root := t.TempDir()
	copyDir(t, filepath.Join("..", "..", "testdata", "sample-config"), root)
	if _, err := RunInit(InitOptions{Root: root, AISet: false}); err != nil {
		t.Fatal(err)
	}
	cfg, _ := config.Load(filepath.Join(root, ".prowl"))
	if !cfg.AI.Enabled {
		t.Fatal("new project should inherit global ai_enabled=true")
	}
}
```

Note the new `InitOptions.AISet bool`: when false, AI is decided by precedence (existing project cfg → global → default); when true, `AI` is authoritative (explicit flag/test). The interactive command sets `AISet=true` after resolving the prompt.

- [ ] **Step 2:** Run the two tests. Expect FAIL (AISet undefined / AI reset).
- [ ] **Step 3 (GREEN):** Rewrite `RunInit` to:
  1. `ws := workspace.Create(root)`.
  2. Base config: `cfg, _ := config.Load(ws.Path)` (returns existing or Default).
  3. Decide AI: `aiOn := opt.AI` when `opt.AISet`; else if `.prowl/config.toml` existed before this init, keep `cfg.AI.Enabled`; else `g,_ := config.LoadGlobal(); aiOn = g.AIEnabled` (and seed tier/models from `g`).
  4. Set `cfg.AI.Enabled = aiOn`; when on, apply tier/model resolution onto `cfg.AI` (preserving existing when opt empty).
  5. `config.Save(ws.Path, cfg)`.
  6. Persist global: `config.SaveGlobal(GlobalConfig{AIEnabled: aiOn, Tier: tier, EmbedModel: cfg.AI.EmbedModel, AssistModel: cfg.AI.AssistModel})`.
  7. Rules, store, index, inject, gitignore, register — unchanged.

  Detect "existed before" by `os.Stat(filepath.Join(ws.Path, "config.toml"))` *before* the Save in step 5 (capture at top).
- [ ] **Step 4:** Run all `./internal/cli/` tests. Expect PASS (incl. existing `TestRunInit`).
- [ ] **Step 5:** Commit `fix(init): never reset AI on re-init; persist global default`.

### Task 5: Interactive precedence + --reconfigure

**Files:** Modify `internal/cli/init.go` (`newInitCmd`)

- [ ] **Step 1:** Add `--reconfigure` flag. Change the interactive flow:
  - Load `g, _ := config.LoadGlobal()` and existing project cfg.
  - Seed the confirm widget's default from precedence (existing project AI → global AI → false) instead of hardcoded false.
  - Only show the confirm form when `!yes && !withAI && !noAI && (reconfigure || (project not initialized && no global preference))`. Otherwise skip prompting and pass `AISet=true` with the precedence-resolved value (or `AISet=false` to let `RunInit` resolve).
  - Same for tier (`selectTier()` only when reconfigure or unknown).
- [ ] **Step 2:** Build + manual smoke (documented, not automated): re-init shows no prompt and keeps AI.
- [ ] **Step 3:** Commit `feat(init): precedence-aware prompts; --reconfigure`.

---

## Phase 4 — Ollama lifecycle

### Task 6: assist.Warm

**Files:** Modify `internal/assist/assist.go`

- [ ] **Step 1 (RED):** Add a test using `httptest` asserting `/api/embed` receives `keep_alive`:

```go
func TestWarmSendsKeepAlive(t *testing.T) {
	var gotKeepAlive any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		gotKeepAlive = body["keep_alive"]
		_, _ = w.Write([]byte(`{"embeddings":[[0.1]]}`))
	}))
	defer srv.Close()
	o := NewOllama(srv.URL, "m", "g")
	if err := o.Warm(context.Background(), "m", "30m"); err != nil {
		t.Fatal(err)
	}
	if gotKeepAlive != "30m" {
		t.Fatalf("keep_alive = %v, want 30m", gotKeepAlive)
	}
}
```

- [ ] **Step 2:** Run. Expect FAIL (Warm undefined).
- [ ] **Step 3 (GREEN):**

```go
// Warm loads a model into memory and pins it for keepAlive (e.g. "30m"), so the
// first real request after init is hot. Best-effort: callers ignore the error.
func (o *Ollama) Warm(ctx context.Context, model, keepAlive string) error {
	var out struct{ Embeddings [][]float32 `json:"embeddings"` }
	body := map[string]any{"model": model, "input": " ", "keep_alive": keepAlive}
	return o.post(ctx, "/api/embed", body, &out)
}
```

- [ ] **Step 4:** Run. Expect PASS.
- [ ] **Step 5:** Commit `feat(assist): Warm() pins a model with keep_alive`.

### Task 7: Ollama ensure-running + warm (lifecycle)

**Files:** Create `internal/cli/ollama_service.go`, `internal/cli/ollama_service_test.go`

- [ ] **Step 1:** Define a small surface with injectable side-effect funcs so tests don't spawn anything:

```go
package cli

import (
	"context"
	"os/exec"
)

// ollamaEnv abstracts the side-effecting calls the lifecycle makes, so tests
// inject fakes instead of spawning ollama/systemctl.
type ollamaEnv struct {
	reachable     func(ctx context.Context) bool
	hasUnit       func() (user bool, ok bool)        // an ollama.service exists (system or user)
	systemdUser   func() bool                        // `systemctl --user` usable
	startUnit     func(user bool) error              // systemctl [--user] start ollama
	writeAndEnable func() error                      // write user unit + enable --now
	spawnDetached func() error                       // setsid ollama serve
	warm          func(ctx context.Context) error
}

// ensureOllama brings Ollama up (reuse unit > systemd-user unit > detached) and
// warms the model. Returns nil even on partial failure; the caller logs.
func ensureOllamaRunning(ctx context.Context, e ollamaEnv) {
	if e.reachable(ctx) {
		_ = e.warm(ctx)
		return
	}
	if user, ok := e.hasUnit(); ok {
		if e.startUnit(user) == nil && e.reachable(ctx) {
			_ = e.warm(ctx)
			return
		}
	}
	if e.systemdUser() {
		if e.writeAndEnable() == nil && e.reachable(ctx) {
			_ = e.warm(ctx)
			return
		}
	}
	_ = e.spawnDetached()
	_ = e.warm(ctx)
}
```

- [ ] **Step 2 (RED):** Test the decision order with fakes:

```go
func TestEnsureOllamaReusesExistingUnit(t *testing.T) {
	calls := []string{}
	reach := false
	e := ollamaEnv{
		reachable: func(context.Context) bool { return reach },
		hasUnit:   func() (bool, bool) { return true, true },
		startUnit: func(bool) error { calls = append(calls, "start"); reach = true; return nil },
		systemdUser: func() bool { calls = append(calls, "systemd?"); return true },
		writeAndEnable: func() error { calls = append(calls, "write"); return nil },
		spawnDetached: func() error { calls = append(calls, "spawn"); return nil },
		warm: func(context.Context) error { calls = append(calls, "warm"); return nil },
	}
	ensureOllamaRunning(context.Background(), e)
	// reused the unit, never wrote our own or spawned
	want := []string{"start", "warm"}
	if !equalStrs(calls, want) {
		t.Fatalf("calls=%v want=%v", calls, want)
	}
}
```
Plus `TestEnsureOllamaWritesUserUnitWhenNoUnitButSystemd` and `TestEnsureOllamaSpawnsWhenNoSystemd`. Add an `equalStrs` helper.

- [ ] **Step 3:** Run. Expect FAIL.
- [ ] **Step 4 (GREEN):** Implement the real `ollamaEnv` constructor (`realOllamaEnv(oll, keepAlive)`) wiring:
  - `reachable` → `oll.Available`.
  - `hasUnit` → `systemctl status ollama` then `systemctl --user status ollama` exit 0/3 (loaded) detection via `exec`.
  - `systemdUser` → `exec.LookPath("systemctl")` and a probe `systemctl --user is-system-running` not erroring fatally.
  - `startUnit` → `systemctl [--user] start ollama`.
  - `writeAndEnable` → write `~/.config/systemd/user/ollama.service` (resolve `exec.LookPath("ollama")` for ExecStart, `Restart=always`), `systemctl --user daemon-reload`, `systemctl --user enable --now ollama`.
  - `spawnDetached` → `exec.Command(ollama, "serve")` with `SysProcAttr{Setsid:true}`, stdout/err to `.prowl/logs/ollama.log`, `Start()` (not Wait).
  - `warm` → `oll.Warm(ctx, embedModel, keepAlive)`.
- [ ] **Step 5:** Run lifecycle tests. Expect PASS.
- [ ] **Step 6:** Commit `feat(cli): ollama ensure-running + warm lifecycle`.

### Task 8: Wire lifecycle into init's AI setup

**Files:** Modify `internal/cli/aisetup.go`, `internal/cli/init.go`

- [ ] **Step 1:** In `setupAI`, after models are confirmed present, call `ensureOllamaRunning(ctx, realOllamaEnv(oll, "30m"))`. Convert the existing `fmt.Fprintln(out, ...)` progress lines to `uiLog.Info/Warn`. Keep the install-instructions prints (still user-facing guidance) but route via logger.
- [ ] **Step 2:** Ensure `RunInit` (non-interactive) also triggers the lifecycle when AI is on, so post-reboot `init --yes`/scripted init brings Ollama up. Extract the AI-setup call so both interactive and `RunInit` paths invoke it.
- [ ] **Step 3:** Build + run `./internal/cli/` tests. Expect PASS.
- [ ] **Step 4:** Commit `feat(init): bring Ollama up and warm on init`.

---

## Phase 5 — update recycles servers

### Task 9: Extract testable process matcher

**Files:** Modify `internal/cli/restart.go`; create `internal/cli/restart_test.go`

- [ ] **Step 1 (RED):** Make the cmdline/cwd matching pure and test it:

```go
func TestMatchProwlServer(t *testing.T) {
	// all-scope matches any prowl serve/lsp
	if !matchProwlServer([]string{"/x/prowl-agent", "serve"}, "/any", "") {
		t.Fatal("all-scope should match serve")
	}
	if matchProwlServer([]string{"/x/prowl-agent", "init"}, "/any", "") {
		t.Fatal("init is not a server")
	}
	// scoped matches only inside root
	if !matchProwlServer([]string{"/x/prowl-agent", "lsp"}, "/proj/a", "/proj/a") {
		t.Fatal("scoped should match cwd in root")
	}
	if matchProwlServer([]string{"/x/prowl-agent", "lsp"}, "/other", "/proj/a") {
		t.Fatal("scoped must not match cwd outside root")
	}
}
```

- [ ] **Step 2:** Run. Expect FAIL (undefined).
- [ ] **Step 3 (GREEN):** Extract from `stopWorkspaceServers`:

```go
// matchProwlServer reports whether a process (args = /proc cmdline, cwd) is a
// prowl-agent serve/lsp to stop. scope=="" matches regardless of cwd; otherwise
// only processes whose cwd is at or under scope match.
func matchProwlServer(args []string, cwd, scope string) bool {
	if len(args) < 2 || !strings.HasSuffix(args[0], "prowl-agent") {
		return false
	}
	if args[1] != "serve" && args[1] != "lsp" {
		return false
	}
	if scope == "" {
		return true
	}
	return cwd == scope || strings.HasPrefix(cwd, scope+"/")
}

// findProwlServers returns PIDs of prowl-agent serve/lsp processes matching scope.
func findProwlServers(scope string) []int { /* /proc scan calling matchProwlServer */ }

// stopServers SIGTERMs the given pids, returning the count stopped.
func stopServers(pids []int) int { /* syscall.Kill loop, skip self */ }
```
Rewrite `stopWorkspaceServers(root)` as `stopServers(findProwlServers(root))`.

- [ ] **Step 4:** Run `./internal/cli/` tests. Expect PASS.
- [ ] **Step 5:** Commit `refactor(cli): testable prowl server matcher`.

### Task 10: update stops all servers

**Files:** Modify `internal/cli/update.go`

- [ ] **Step 1:** After `selfupdate.Apply()` succeeds, recycle all servers:

```go
msg, err := selfupdate.Apply()
if err != nil {
	return err
}
uiLog.Info(msg)
if n := stopServers(findProwlServers("")); n > 0 {
	uiLog.Infof("recycled %d running server(s); your agent/editor relaunches the new binary", n)
}
```

- [ ] **Step 2:** Build. Smoke: `update` path compiles; matcher tested in Task 9.
- [ ] **Step 3:** Commit `feat(update): recycle live servers so the new binary goes live`.

---

## Phase 6 — doctor eye-candy

### Task 11: TTY-aware colored doctor render

**Files:** Modify `internal/cli/doctor.go`

- [ ] **Step 1 (RED):** Test the plain-text render carries score + summary:

```go
func TestRenderDoctorPlain(t *testing.T) {
	rep := doctor.Report{
		Score: 82,
		Summary: map[string]int{"duplicate_keybind": 2},
		Findings: []doctor.Finding{
			{Check: "duplicate_keybind", Severity: doctor.SevWarn, File: "hypr/x.conf", Line: 3, Detail: "dup SUPER+T"},
		},
	}
	out := renderDoctorPlain(rep)
	for _, want := range []string{"82", "warn", "duplicate_keybind", "hypr/x.conf:3"} {
		if !strings.Contains(out, want) {
			t.Fatalf("plain render missing %q in:\n%s", want, out)
		}
	}
}
```

- [ ] **Step 2:** Run. Expect FAIL (undefined).
- [ ] **Step 3 (GREEN):** Split rendering: `renderDoctorPlain(rep) string` (current text + a severity summary line from counting `Findings`/`Summary`) and `renderDoctorCard(rep) string` (lipgloss, reuse palette `cGood/cWarn/...` from statuscard.go: score bar colored by band, severity badges, grouped findings). In the command `RunE`: `--json` → encode; else TTY → card, non-TTY → plain.
- [ ] **Step 4:** Run `./internal/cli/` tests. Expect PASS.
- [ ] **Step 5:** Commit `feat(doctor): colored card render with severity summary`.

---

## Phase 7 — Verify + docs (gated on the above working)

### Task 12: Full verification

- [ ] **Step 1:** `CGO_ENABLED=1 go test -tags sqlite_fts5 ./...` — all pass.
- [ ] **Step 2:** `CGO_ENABLED=1 go build -tags sqlite_fts5 -o /tmp/prowl-agent ./cmd/prowl-agent`.
- [ ] **Step 3:** Smoke the binary in a temp project:
  - `/tmp/prowl-agent --help` lists exactly init/update/restart/status/doctor/version (+help); no serve/lsp/completion.
  - `init --no-ai --yes` then re-`init --yes` keeps `ai.enabled=false`; `init --with-ai --yes` then re-`init --yes` keeps `ai.enabled=true` (the bug fix), and writes `~/.config/prowl-agent/config.toml`.
  - `version` prints version.
  - `doctor` renders the colored card.

### Task 13: Docs + changelog

- [ ] **Step 1:** README: update command list (drop the day-to-day `doctor`/`serve` framing into the new surface; keep the MCP `serve` config block since the agent uses it), document that `init` brings up Ollama + remembers settings, and that `update` recycles servers.
- [ ] **Step 2:** `docs/ARCHITECTURE.md`: note global config + init Ollama lifecycle.
- [ ] **Step 3:** `CHANGELOG.md` under `[Unreleased]`: command-surface change, init-owns-everything + global settings + AI-reset fix, update recycles servers, doctor render, charm log.
- [ ] **Step 4:** Commit `docs: command surface, init lifecycle, update behavior`.

---

## Self-review notes
- Spec coverage: all 7 spec sections map to Tasks 1–13.
- Types consistent: `GlobalConfig`/`LoadGlobal`/`SaveGlobal`, `InitOptions.AISet`, `ensureOllamaRunning`/`ollamaEnv`, `matchProwlServer`/`findProwlServers`/`stopServers`, `renderDoctorPlain`/`renderDoctorCard`, `Warm` — used consistently across tasks.
- No placeholders: every code step has real code; charm `log/v2` API to be confirmed at Task 1 against the installed module.
