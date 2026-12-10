# CLI consolidation + init-owns-everything — design

Date: 2026-06-10
Status: proposed (awaiting review)

## Problem

The CLI has grown a confusing surface and a settings bug:

- Too many visible commands. The user wants exactly: `init`, `update`,
  `restart`, `status`, `doctor`, `version`, `help`. (`doctor` was initially
  excluded then kept by request, with a nicer presentation.)
- `serve` reads as a redundant "start" command. In reality it is the MCP stdio
  entry point the coding agent spawns; the user never types it. Same for `lsp`
  (editor-spawned). They are mechanically required and must stay, but should not
  appear in `help`.
- Re-running `init` silently disables AI: `RunInit` always starts from
  `config.Default()` (`AI.Enabled=false`) and never loads the existing
  `.prowl/config.toml`, so a previously-saved `ai.enabled=true` is overwritten.
  The interactive confirm also defaults to "Skip". Result: AI keeps reverting to
  off, especially after a reboot when the user re-runs `init`.
- No persistent, binary-wide settings: AI on/off and tier live only per project,
  so each new project re-prompts and there is no remembered default.
- Ollama is not kept alive. On this machine Ollama is installed at
  `/usr/local/bin/ollama` with **no** systemd service, so after a reboot nothing
  starts it; semantic search silently runs structural-only until something brings
  Ollama up and warms the model.
- `update` only replaces the binary; the already-running agent-spawned `serve`
  keeps executing the old code in memory until it is manually restarted.

## Goals

1. Reduce the visible command surface to exactly the seven listed; keep `serve`
   and `lsp` working but hidden.
2. Make `init` the single command that sets everything up and is safe to re-run
   (idempotent), including bringing Ollama up and warming models for long
   sessions.
3. Stop `init` from ever silently disabling AI; honor an explicit precedence.
4. Persist AI/tier preferences globally so the binary remembers them.
5. Make `update` leave the new binary actually live by recycling the
   agent/editor-spawned servers.
6. Keep `doctor` but give it a richer, colored presentation; adopt
   `charm.land/log/v2` for styled, TTY-aware multi-step progress output.

## Non-goals

- Turning prowl-agent into a long-lived daemon or switching MCP off stdio. The
  architecture stays "no daemon, each client spawns the binary".
- Managing Ollama from `restart` (kept deliberately Ollama-independent so an
  Ollama hiccup can never block a rebuild/restart).
- Changing index/query/graph/store behavior.

## Decisions (resolved with the user)

- **Ollama persistence: hybrid.** Prefer a systemd *user* service for
  reboot-persistence; fall back to a detached `ollama serve` for the session when
  systemd is unavailable.
- **Settings scope: global default + preserve per-project.** A global config
  remembers AI/tier; re-init never resets a project; new projects inherit the
  global default without re-prompting.
- **`doctor`: keep visible, enhance.** Colored score + severity summary +
  grouped findings; plain text when piped; `--json` unchanged.
- **Logging: `charm.land/log/v2`** to stderr, TTY-aware, Catppuccin-styled.
- **D1:** `update` stops *all* the user's `prowl-agent serve`/`lsp` processes
  (every project), because it replaces the one shared binary. `restart` stays
  current-project-scoped.
- **D2:** systemd user `ollama.service` with `Restart=always`. Do **not** force
  `OLLAMA_KEEP_ALIVE` (pinning models in VRAM) by default.
- **D3:** `charm` log writes to stderr; stdout and `--json` stay pipe-clean.

## Command surface

Visible: `init`, `update`, `restart`, `status`, `doctor`, `version`, `help`.

- `cli.Register` keeps adding `init`, `status`, `doctor`, `serve`, `lsp`,
  `update`, `restart`, and adds a new `version` subcommand.
- `serve` and `lsp` remain `Hidden: true` (already are).
- Hide cobra's auto `completion` command:
  `root.CompletionOptions.HiddenDefaultCmd = true` in `cmd/prowl-agent/main.go`.
- `version` subcommand prints version + embedded commit + update status (reuses
  `selfupdate.Check`). The `--version` flag stays.
- `help` is cobra-provided.

The README/AGENTS.md references to `prowl-agent serve` inside MCP config stay —
that is how the agent launches the server, not a user command.

## `init` redesign

`RunInit` and the interactive command change so AI is chosen by precedence and is
never silently reset.

### AI-enable precedence (highest wins)

1. Explicit flag: `--with-ai` / `--no-ai`.
2. Existing project config (`config.Load(ws.Path)`) when `.prowl/config.toml`
   already exists (re-init).
3. Global default config (new project).
4. Interactive prompt — only when none of the above decided it, the session is
   interactive, and `--yes` was not passed.

New flag `--reconfigure` forces the prompts even when a project/global value
exists (the escape hatch to change a remembered choice).

### Config handling

- `RunInit` loads the *existing* project config as its base (falling back to the
  global default, then `config.Default()`), then merges the resolved AI settings
  over it. It no longer starts from `config.Default()` unconditionally, so
  user-edited `ignore`/`languages` and a prior `ai.enabled` survive re-init.
- After deciding, `init` writes the project config **and** updates the global
  config so the choice is remembered binary-wide.

### Ollama lifecycle (only when AI is enabled)

A small state machine, each step idempotent and safe to re-run:

1. **Installed?** If `ollama` is not on PATH and not reachable: interactive →
   offer the official installer; non-interactive → print the install command and
   stop the AI setup (structural search still works).
2. **Running?** If not reachable:
   - An ollama unit already exists (system or user `ollama.service`) → start it
     (`systemctl [--user] start ollama`) rather than writing our own, so we never
     duplicate a unit the official installer or the user already manages.
   - else, systemd available (`systemctl --user` works) → write a user unit at
     `~/.config/systemd/user/ollama.service`
     (`ExecStart=<resolved ollama> serve`, `Restart=always`), then
     `systemctl --user daemon-reload` and `systemctl --user enable --now
     ollama`. Survives reboot.
   - else → spawn `ollama serve` detached (`setsid`, stdout/stderr to a log under
     `.prowl/logs/`), then poll `Available` for a few seconds.
3. **Models present?** Pull missing tier models (interactive confirm; otherwise
   print the `ollama pull` command).
4. **Warm.** One tiny embed call against the embed model with a bounded long
   `keep_alive` (a session-length window, e.g. ~30m — not infinite, so VRAM is
   not pinned, consistent with D2), so the first real query is hot. Requires
   passing `keep_alive` on the embed request (new optional path in `assist`).

All Ollama steps are best-effort: any failure degrades to structural-only with a
clear log line, never aborts `init`.

### Reboot story

Re-running `init` after a reboot: detects the existing `.prowl`, keeps AI on
(precedence rule 2), brings Ollama back up (step 2), re-warms (step 4), refreshes
the index. No prompts, no `ai=false`.

## Persistent global settings

New global config, separate from the existing project registry.

- Location: `$XDG_CONFIG_HOME/prowl-agent/config.toml`, fallback
  `~/.config/prowl-agent/config.toml`.
- Schema (TOML):
  ```toml
  ai_enabled = true
  tier = "smart"
  embed_model = "qwen3-embedding:4b"   # resolved model, optional
  assist_model = "gemma4:e2b"          # resolved model, optional
  ```
- New functions in `internal/config`: `GlobalConfig` struct, `LoadGlobal()`
  (returns zero-value/defaults when absent), `SaveGlobal(GlobalConfig)`.
- `init` reads it to seed new-project defaults and writes it after a decision.
- The existing `registry.json` ($XDG_STATE_HOME) still tracks the *list* of
  initialized projects and remains unchanged.

## `update` redesign

`update` → `selfupdate.Apply()` (unchanged) → on success, stop running
`prowl-agent serve`/`lsp` processes so the agent/editor relaunch the new binary.

- Refactor `restart.go`'s process scan into a reusable, testable matcher:
  `findProwlServers(scopeRoot string) []int` where an empty `scopeRoot` matches
  all `prowl-agent serve`/`lsp` processes regardless of cwd, and a non-empty one
  keeps the current cwd-scoped behavior.
- `update` calls it with empty scope (D1); `restart` keeps its cwd scope.
- Output via the charm logger: replaced version + count of servers recycled.

## `restart`

Unchanged behavior (rebuild structural index from scratch + stop this project's
servers). It now benefits from the new binary automatically because the
relaunched server is the updated one. No Ollama management added here.

## `doctor` presentation

- Terminal (TTY): render with lipgloss + the existing Catppuccin palette from
  `statuscard.go`:
  - Health score as a colored bar (green ≥ good, yellow mid, red low).
  - Severity summary line built from `Report.Summary` (errors / warns / info
    counts) and total findings.
  - Findings grouped by severity, each with a colored severity badge, muted
    `file:line`, and the detail text.
- Non-TTY (piped) → current plain text. `--json` → unchanged
  (`json.Encode(rep)`).
- Reuse the `isTTY` helper and palette already in `statuscard.go`; factor shared
  styles if needed.

## Logging with charm `log`

- Add dependency `charm.land/log/v2` (consistent with the project's `charm.land`
  v2 namespace; verified available as `v2.0.0`).
- A shared logger constructed once (e.g. `internal/cli/log.go`): writes to
  **stderr**, level styles colored to the Catppuccin palette, TTY-aware (plain
  when stderr is not a terminal).
- Replace ad-hoc `fmt.Fprintf(out, ...)` *progress* prints in `init`, `update`,
  `restart`, and `aisetup` with leveled log calls (info for steps, warn for
  degraded paths, error for failures).
- Command *results* meant for machine consumption stay on stdout untouched:
  `status` card/plain/JSON, `doctor` plain/JSON.

## File-by-file impact

- `cmd/prowl-agent/main.go` — hide `completion`; keep `Version`.
- `internal/cli/cli.go` — register `version`; wording unchanged otherwise.
- `internal/cli/version.go` (new) — `version` subcommand.
- `internal/cli/init.go` — load-existing-config base, AI precedence,
  `--reconfigure`, global-config seed/write, call Ollama lifecycle.
- `internal/cli/aisetup.go` — add "ensure running" (systemd unit / detached
  spawn) and "warm" steps; convert prints to the logger.
- `internal/cli/ollama_service.go` (new) — systemd-user unit write/enable and
  detached-spawn fallback, behind injectable funcs for tests.
- `internal/cli/update.go` — recycle servers after a successful apply.
- `internal/cli/restart.go` — extract `findProwlServers(scope)`; keep behavior.
- `internal/cli/doctor.go` — TTY-aware colored rendering.
- `internal/cli/log.go` (new) — shared charm logger.
- `internal/config/config.go` — `GlobalConfig`, `LoadGlobal`, `SaveGlobal`.
- `internal/assist/assist.go` — optional `keep_alive` on embed (warm path).
- `go.mod` / `go.sum` — add `charm.land/log/v2`.
- `README.md`, `CHANGELOG.md`, `docs/ARCHITECTURE.md` — document the new command
  surface, init responsibilities, global settings, and update behavior.

## Error handling

- Ollama steps are best-effort and logged; `init` always completes structural
  setup even if AI setup degrades.
- Missing systemd → detached spawn fallback (no error surfaced as fatal).
- `update` recycling is best-effort: a failed SIGTERM is logged, not fatal; the
  binary is still updated.
- Global config read errors fall back to defaults; write errors are logged but do
  not fail `init` (project setup already succeeded).

## Testing

- **Regression (the bug):** `RunInit` with a pre-existing `config.toml` that has
  `ai.enabled=true` keeps AI on after re-init (no flags). New-project inherits
  the global default. `--with-ai`/`--no-ai` override both.
- **Global config:** `SaveGlobal`/`LoadGlobal` round-trip; absent file returns
  defaults.
- **Server matching:** `findProwlServers("")` selects serve/lsp regardless of
  cwd; a scoped root selects only matching cwds. Test the predicate by feeding
  synthetic cmdline/cwd inputs (refactor the scan so the matching logic is pure
  and unit-testable without /proc).
- **doctor render:** plain-text path asserts score and severity-summary
  substrings appear; assert structure, not exact ANSI styling.
- **Ollama lifecycle:** the installed/running → action decisions run against
  injected fakes (no real ollama/systemctl spawned). Verify: reachable → no
  action + warm attempted; unreachable + systemd present → unit write + enable
  called; unreachable + no systemd → detached spawn called.

Existing tests that must keep passing: `TestRunInit` (idempotent re-init),
`TestServeProcessE2E` (serve still spawnable over stdio), `resolvemodels_test`,
`statuscard_test`, `aisetup_test`.

## Open risks

- systemd-user availability varies; the detached fallback covers the gap but a
  detached `ollama serve` dies on logout/reboot (acceptable: re-run `init`).
- `update` recycling assumes the agent/editor relaunches the stdio server on next
  use — the same assumption `restart` already relies on.
