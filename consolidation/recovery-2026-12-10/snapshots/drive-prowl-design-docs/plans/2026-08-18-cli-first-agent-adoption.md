# CLI-first agent adoption implementation plan

> **For the implementing agent:** Use the `executing-plans` skill for inline
> execution or `subagent-driven-development` if that handoff is selected. Use
> `using-git-worktrees` before touching implementation. Use
> `test-driven-development` for every behavior change and
> `verification-before-completion` before any completion claim.

**Goal:** Make fresh Claude and OMP agents choose the `prowl-agent` CLI before
broad repository grep/glob/read for semantic and structural questions, while
preserving native literal and filename searches, then publish and locally
install stable `v0.15.6`.

**Architecture:** Keep `prowl-agent` as the single execution path. Replace the
branded exploration skill with a generic `code-search` skill, bundle native
Claude and OMP capability assets, install those assets safely at user scope,
add non-blocking routing advisories and integration health, and validate tool
choice through blind control/treatment sessions. MCP remains available but is
not part of the agent-facing routing workflow.

**Tech stack:** Go 1.26, Cobra, existing `huh` dependency, `embed.FS`, `os.Root`,
JSON, Claude plugin/skill/agent/hook files, OMP skill/agent/extension files, and
the existing SQLite `sqlite_fts5` build tag.

**Source specification:**
`docs/superpowers/specs/2026-08-18-cli-first-agent-adoption-design.md` (local-only
by repository policy).

## Hard execution constraints

- The first source edit MUST be `cmd/prowl-agent/main.go` from `v0.15.5` to
  `v0.15.6`.
- Build and install a release-flags local `v0.15.6` binary immediately after
  that edit. Do not run any test, smoke, or behavioral probe before the binary
  reports `v0.15.6`.
- Work in an isolated worktree, but finish by fast-forwarding local `main` and
  pushing `main` directly. Do not open a pull request.
- Do not add co-author trailers or AI attribution. Every commit must be authored
  only by the repository owner. Delegated workers, if used, must not commit.
- Keep grep/glob/read available. Advisories are non-blocking and may not rewrite
  tool input or approve permissions.
- Raw trial transcripts and generated comparison reports are local artifacts;
  do not commit them.
- The repository pre-commit hook intentionally rejects
  `docs/superpowers/{specs,plans}/`; do not bypass it.

---

## Task 1: Create the isolated branch and satisfy the version gate

**Files:**
- Modify: `cmd/prowl-agent/main.go:12`
- Local artifact only: `/home/nero/Work/prowl-agent/bin/prowl-agent`
- Local artifact only: `/home/nero/Work/prowl-agent/bin/prowl-agent.sha256`

**Step 1: Create or enter the isolated worktree**

Use the `using-git-worktrees` skill. Prefer the existing ignored
`.worktrees/` directory and create branch `feat/cli-first-agent-adoption` from
current `main`. Do not run baseline tests yet; the explicit version gate
supersedes the normal worktree baseline order.

**Step 2: Verify the source version is the expected predecessor**

Read `cmd/prowl-agent/main.go:1-20`. It must contain:

```go
var version = "v0.15.5"
```

If it differs, stop and reconcile the release sequence rather than guessing.

**Step 3: Make the first source edit**

Change only that declaration:

```go
var version = "v0.15.6"
```

**Step 4: Build the local binary with the exact release flags**

From the isolated worktree, target the live binary path explicitly:

```sh
CGO_ENABLED=1 go build -tags sqlite_fts5 -trimpath \
  -ldflags "-s -w -X main.version=v0.15.6" \
  -o /home/nero/Work/prowl-agent/bin/prowl-agent ./cmd/prowl-agent
shasum -a 256 /home/nero/Work/prowl-agent/bin/prowl-agent \
  > /home/nero/Work/prowl-agent/bin/prowl-agent.sha256
/home/nero/Work/prowl-agent/bin/prowl-agent --version
```

Expected output contains exactly `v0.15.6` as the semantic version.

**Step 5: Commit the version gate**

```sh
git add cmd/prowl-agent/main.go
git commit -m "chore: bump version to v0.15.6"
```

Inspect the commit output. It must contain no attribution trailer.

**Step 6: Establish the post-gate baseline**

Only now run:

```sh
CGO_ENABLED=1 go test -tags sqlite_fts5 ./...
```

Expected: PASS. If it fails before feature work, report the exact pre-existing
failure and do not conflate it with later changes.

---

## Task 2: Replace the exploration skill with the CLI-first `code-search` contract

**Files:**
- Modify: `skills/skills_test.go:12-61`
- Create: `skills/code-search/SKILL.md`
- Create: `skills/legacy/prowl-repo-exploration/SKILL.md`
- Remove: `skills/prowl-repo-exploration/SKILL.md`
- Modify: `skills/skills.go:1-65`
- Modify: `internal/setup/service_test.go:506-660`
- Modify: `internal/setup/service.go:41-68,453-530,532-579,1072-1108,1155-1193`
- Modify: `internal/setup/agents.go:1-68`

**Step 1: Write failing skill-selection tests**

In `skills/skills_test.go`, add observable assertions that:

- `All()` contains `code-search`;
- `All()` does not contain `prowl-repo-exploration` or the `legacy` directory;
- the `code-search` frontmatter name matches its directory;
- its description names repository/code search, symbols, callers, structure,
  architecture, and impact as triggers;
- its body invokes `prowl-agent` CLI commands;
- its body does not present MCP as a transport choice and does not contain
  `search_context`, `read_symbol`, or `mcp__` tool names;
- its opening section states that grep is for exact literal/regex searches and
  glob is for filename patterns.

Keep assertions semantic: check required routing phrases and commands, not the
entire Markdown file byte-for-byte.

**Step 2: Write failing project migration tests**

Update `TestSetupApplyInstallsAndRemovesEmbeddedSkills` and
`TestSetupAgentSkillsInstallsToStandardLocation` to expect `code-search`.
Add table-driven cases proving:

1. an exact old Prowl-owned `prowl-repo-exploration` file is planned for removal
   and disappears when setup is applied;
2. a locally edited old file is left untouched and appears in `Plan.Blocked`;
3. the new skill installs alongside the preserved conflict rather than deleting
   user work;
4. generated `AGENTS.md`, `.omp/RULES.md`, and the project OMP scout instruct the
   CLI first and no longer say MCP is preferred.

**Step 3: Run the narrow tests and confirm failure**

```sh
CGO_ENABLED=1 go test -tags sqlite_fts5 ./skills ./internal/setup \
  -run 'TestEachSkill|TestCodeSearch|TestSetup.*Skill|TestSetup.*Routing'
```

Expected: FAIL because `code-search`, legacy migration, and CLI-first generated
content do not exist yet.

**Step 4: Create the canonical skill and legacy ownership copy**

Create `skills/code-search/SKILL.md` with:

- `name: code-search`;
- a trigger-rich one-line description suitable for metadata-only selection;
- the routing table from the approved specification;
- Prowl-first instructions for semantic/structural discovery;
- bounded `def`, `outline`, and `peek` follow-ups;
- native grep/glob exceptions;
- no MCP branching and no marketing prose.

Copy the exact pre-change skill body into
`skills/legacy/prowl-repo-exploration/SKILL.md`, then remove the active old
path. The legacy copy exists only for ownership-safe migration and must never be
returned by `All()`.

**Step 5: Extend the embedded skill registry for legacy lookup**

In `skills/skills.go`:

- embed active `*/SKILL.md` and `all:legacy/**`;
- keep `All()` limited to active one-level skill directories;
- add a small `Legacy(name string) (Skill, bool)` lookup for exact historical
  bytes;
- do not add a generic asset registry yet.

**Step 6: Implement safe project migration**

In `internal/setup/service.go`:

- add a distinct legacy-skill removal action kind;
- include legacy removal actions for each selected skill root;
- during planning, omit missing legacy files, permit exact legacy bytes, and
  convert modified/symlinked/unverifiable destinations to `BlockedAction`;
- during apply, remove only the exact legacy body;
- during integration removal, remove current skills and any exact legacy copy;
- preserve transaction rollback behavior.

Reuse `readRootFile`, `removeOwnedFile`, snapshots, and `os.Root`; do not create a
second filesystem mutation system.

**Step 7: Make all generated routing CLI-first**

Update `agentsBlock` and `rulesBlock` in `internal/setup/service.go` so the first
choice is the CLI command table and MCP is at most an optional compatibility
surface outside the routing instructions.

Rewrite the existing project-level OMP `scout` override in
`internal/setup/agents.go` to execute read-only `prowl-agent` CLI commands via
`bash`, followed by bounded reads. Preserve its read-only output schema and
`@smol` model contract. Remove MCP tool names from its allowed tools and body.
The project override remains named `scout` because OMP's host policy delegates
exploration to that built-in name; the new user-level package adds the explicit
`code-scout` agent later.

**Step 8: Run targeted tests**

```sh
gofmt -w skills/skills.go skills/skills_test.go \
  internal/setup/service.go internal/setup/service_test.go \
  internal/setup/agents.go
CGO_ENABLED=1 go test -tags sqlite_fts5 ./skills ./internal/setup
```

Expected: PASS.

**Step 9: Commit**

```sh
git add skills internal/setup
git commit -m "feat(skills): make code search CLI-first"
```

---

## Task 3: Bundle native Claude and OMP capability assets

**Files:**
- Create: `skills/native/claude/.claude-plugin/plugin.json`
- Create: `skills/native/claude/commands/search.md`
- Create: `skills/native/claude/agents/code-scout.md`
- Create: `skills/native/claude/hooks/hooks.json`
- Create: `skills/native/omp/agents/code-scout.md`
- Create: `skills/native/omp/extensions/prowl-routing.ts`
- Modify: `skills/skills.go`
- Modify: `skills/skills_test.go`

**Step 1: Write failing native-asset tests**

Add tests that load the future native asset bundle and assert:

- deterministic asset ordering and unique relative paths;
- Claude `plugin.json` parses as JSON, is named `prowl`, and contains a version
  placeholder rather than a stale release;
- Claude exposes `commands/search.md`, `agents/code-scout.md`, and a
  `PreToolUse` hook matching `Grep|Glob|Bash`;
- the explicit command delegates to the canonical CLI decision table;
- both agent definitions are read-only and start structural discovery with
  `prowl-agent`;
- the OMP extension is non-blocking: it has no `block: true`, does not replace
  input, and only appends advisory result context;
- no native asset contains an MCP tool name.

**Step 2: Confirm failure**

```sh
CGO_ENABLED=1 go test -tags sqlite_fts5 ./skills -run 'TestNative'
```

Expected: FAIL because the bundle is absent.

**Step 3: Add the native files**

Claude plugin layout:

```text
.claude-plugin/plugin.json
commands/search.md
agents/code-scout.md
hooks/hooks.json
skills/<canonical skills copied by installer>
```

Use `{{VERSION}}` only in the manifest template. The hook command must be:

```text
prowl-agent _search-advisory
```

It must not depend on `jq`, Python, a shell interpolation of tool input, or a
network call.

The OMP `code-scout` uses native frontmatter, read-only tools, and the same
structured handoff shape as the existing scout. The extension observes
`tool_result` for broad `grep`, `glob`, and equivalent shell searches and
appends the shared routing reminder without blocking or rewriting anything.

**Step 4: Expose native templates from `skills`**

Extend the embed pattern with `all:native/**`. Add an `Asset` value containing
client, relative path, content, and executable mode, plus a deterministic
`Native(client string)` accessor. Keep this concrete; do not introduce a plugin
framework or generic provider abstraction.

**Step 5: Run tests and commit**

```sh
gofmt -w skills/skills.go skills/skills_test.go
CGO_ENABLED=1 go test -tags sqlite_fts5 ./skills
git add skills
git commit -m "feat(skills): bundle native agent integrations"
```

---

## Task 4: Implement the ownership-safe user installer domain

**Files:**
- Create: `internal/setup/user_skills.go`
- Create: `internal/setup/user_skills_test.go`
- Modify if reuse requires it: `internal/setup/harness.go:24-46`

**Step 1: Write failing plan tests**

Define tests around an options value with explicit temporary `Home`, `StateDir`,
`Version`, and detected clients. Cover:

- Claude destinations under `~/.claude/skills/prowl/`, including canonical
  skills copied into the plugin;
- OMP destinations under `~/.omp/agent/skills/`, `agents/`, and `extensions/`;
- exact path preview ordering;
- first install actions;
- all-current no-op actions;
- update of bytes matching the previously recorded checksum;
- conflict for a locally modified managed file;
- conflict for a pre-existing file with no Prowl ownership record;
- exact legacy skill removal and modified legacy preservation;
- symlink/non-regular destination rejection;
- package version substitution in Claude's manifest.

**Step 2: Write failing apply and rollback tests**

Prove:

- `Approved: false` writes nothing;
- applying an unchanged plan is idempotent;
- a stale plan is rejected if a destination changes between plan and apply;
- a forced mid-apply write failure restores every earlier file and the prior
  manifest;
- the manifest records schema, package version, asset ID, destination, and the
  checksum of installed bytes;
- state JSON never contains file contents or absolute paths outside the user's
  integration roots.

Use a narrow injected write failure function in tests; do not add a production
fault-injection interface.

**Step 3: Confirm failure**

```sh
CGO_ENABLED=1 go test -tags sqlite_fts5 ./internal/setup \
  -run 'TestUserSkill|TestUserIntegration'
```

Expected: FAIL because the domain does not exist.

**Step 4: Implement concrete planning and application**

In `internal/setup/user_skills.go`, add:

- `UserInstallOptions`;
- plan/action/conflict/manifest structs with JSON tags;
- `PlanUserSkills`;
- `ApplyUserSkills` requiring explicit approval and a matching plan digest;
- `VerifyUserSkills` / health primitives reused by Task 6.

Use the existing `DetectInstalledHarnesses` result in production and explicit
clients in tests. Use `os.Root`, the package's existing safe relative-path and
atomic-write helpers, snapshots, and in-memory rollback. Write the ownership
manifest last with an atomic replacement. Use the existing XDG state convention:
`$XDG_STATE_HOME/prowl-agent/agent-assets.json`, falling back to
`~/.local/state/prowl-agent/agent-assets.json`.

Only these cases are writable:

1. destination missing;
2. destination bytes equal the checksum recorded for that same asset/path;
3. exact embedded legacy bytes being removed.

Everything else is a conflict. No network access and no recursive search of the
home directory.

**Step 5: Run tests and commit**

```sh
gofmt -w internal/setup/user_skills.go internal/setup/user_skills_test.go
CGO_ENABLED=1 go test -tags sqlite_fts5 ./internal/setup

git add internal/setup
git commit -m "feat(setup): add safe user skill installer"
```

---

## Task 5: Add `prowl-agent skills` and the Claude advisory helper

**Files:**
- Create: `internal/cli/skills.go`
- Create: `internal/cli/skills_test.go`
- Modify: `internal/cli/cli.go:9-30`
- Modify: `internal/cli/agentcommands_test.go:20-72`
- Modify: `scripts/release-smoke.sh:1-40`

**Step 1: Inspect symbol references before changing registration**

Use LSP references for `Register` and Prowl references for the same symbol. This
is a call-tree change; migrate every caller in one cutover.

**Step 2: Write failing command tests**

Test a small `runSkills` function with injected input/output and an explicit
`interactive` boolean:

- non-interactive mode prints the exact plan and writes nothing;
- empty input and `n` keep the default No and write nothing;
- `y` applies the reviewed plan once;
- conflicts remain unchanged and are clearly printed;
- output names the required client restart/reload;
- the public command accepts no positional arguments and has no confirmation
  bypass flag or subcommand;
- command-tree coverage includes `skills` while the helper stays hidden.

Do not test terminal implementation details; test observable writes and output.

**Step 3: Write failing advisory-helper tests**

Feed representative Claude `PreToolUse` JSON into the hidden command logic.
Assert:

- repository-wide `Grep`, `Glob`, and shell `rg`/`grep`/`find` produce valid
  hook JSON with `hookEventName: PreToolUse` and `additionalContext`;
- the JSON has no `permissionDecision`, so it cannot approve, ask, defer, or
  deny;
- a `prowl-agent` Bash call produces no advisory;
- a read of an already named file and a bounded native search produce no
  advisory;
- malformed or unknown input fails open with no output and exit success;
- tool input is never echoed in output.

**Step 4: Confirm failure**

```sh
CGO_ENABLED=1 go test -tags sqlite_fts5 ./internal/cli \
  -run 'TestSkills|TestSearchAdvisory|TestAgentFacingCommands'
```

Expected: FAIL because neither command exists.

**Step 5: Implement the public command**

`newSkillsCmd(version string)` must:

1. detect Claude/OMP;
2. build the setup plan;
3. render every action/conflict;
4. refuse writes unless stdin and stdout are interactive;
5. prompt once with `[y/N]`;
6. apply only on explicit `y` or `yes`;
7. verify and print restart/health instructions.

Use a plain line prompt through Cobra's input/output streams so behavior is
unit-testable. Do not add flags beyond inherited global output flags.

**Step 6: Implement the hidden hook command**

`newSearchAdvisoryCmd()` reads one JSON object from stdin, classifies only broad
search operations, and prints either nothing or Claude's structured
`additionalContext` response. It is hidden from normal help. Keep the classifier
small and conservative; false negatives are preferable because the hook is an
advisory, not policy enforcement.

Register both commands in `internal/cli/cli.go`, passing the root version to the
public installer.

**Step 7: Extend the release smoke**

With temporary HOME/XDG directories, pipe non-interactive invocation of:

```sh
prowl-agent skills
```

Assert it reports a preview/no-write result and creates no agent assets. Do not
invoke interactive installation in CI.

**Step 8: Run tests, rebuild, and install the current local binary**

```sh
gofmt -w internal/cli/skills.go internal/cli/skills_test.go \
  internal/cli/cli.go internal/cli/agentcommands_test.go
CGO_ENABLED=1 go test -tags sqlite_fts5 ./internal/cli ./internal/setup ./skills
CGO_ENABLED=1 go build -tags sqlite_fts5 -trimpath \
  -ldflags "-s -w -X main.version=v0.15.6" \
  -o /home/nero/Work/prowl-agent/bin/prowl-agent ./cmd/prowl-agent
/home/nero/Work/prowl-agent/bin/prowl-agent --version
```

Expected version: `v0.15.6`.

Run the real interactive installer through a supervised PTY, review its preview,
answer `y`, then start fresh Claude and OMP sessions before integration smoke.

**Step 9: Commit**

```sh
git add internal/cli scripts/release-smoke.sh
git commit -m "feat(cli): install agent-native skills"
```

---

## Task 6: Add integration health to doctor

**Files:**
- Modify: `internal/setup/user_skills.go`
- Modify: `internal/setup/user_skills_test.go`
- Modify: `internal/cli/doctor.go:23-116,142-221`
- Create or modify: `internal/cli/doctor_integrations_test.go`
- Modify: `internal/cli/cli.go:9-30` only if version wiring requires it

**Step 1: Write failing domain health tests**

Cover statuses:

- client absent;
- detected but missing;
- current;
- stale package version;
- locally modified/conflicted;
- CLI unavailable on the supplied client PATH;
- CLI version mismatched;
- fresh-session/reload required after an install.

Health is read-only and must not create the state directory.

**Step 2: Write failing CLI tests**

For `prowl-agent doctor --integrations`:

- run outside any Prowl project;
- assert concise human output names each detected client and status;
- assert `--format json` round-trips the domain report;
- assert it does not attempt to open `.prowl/index.db`;
- reject incompatible repository-only `--profile`, `--baseline`, `--fail-on`,
  `sarif`, or `shields` combinations with actionable errors.

Existing `doctor` behavior without `--integrations` must remain byte-compatible.

**Step 3: Confirm failure**

```sh
CGO_ENABLED=1 go test -tags sqlite_fts5 ./internal/setup ./internal/cli \
  -run 'Test.*IntegrationHealth|TestDoctorIntegrations'
```

**Step 4: Implement and render**

Reuse the installer plan/manifest reader. Obtain the running version from the
root command; do not duplicate the source version. Keep human and JSON output
as views over one report type.

**Step 5: Verify and commit**

```sh
gofmt -w internal/setup/user_skills.go internal/setup/user_skills_test.go \
  internal/cli/doctor.go internal/cli/doctor_integrations_test.go
CGO_ENABLED=1 go test -tags sqlite_fts5 ./internal/setup ./internal/cli
/home/nero/Work/prowl-agent/bin/prowl-agent doctor --integrations --format json

git add internal/setup internal/cli
git commit -m "feat(doctor): verify agent integrations"
```

Rebuild the local binary before the real doctor command if the prior binary does
not yet include this task.

---

## Task 7: Build the blind agent-adoption evaluation harness

**Files:**
- Create: `internal/agenteval/eval.go`
- Create: `internal/agenteval/eval_test.go`
- Create: `cmd/agent-adoption-eval/main.go`
- Create: `testdata/agent-adoption/prompts.json`

**Step 1: Define the prompt manifest without tool hints**

Create separate `tuning` and `held_out` arrays. Each case contains:

- stable ID;
- fixture name/source;
- ordinary user prompt;
- class: `structural`, `literal`, `filename`, or `known_file`;
- expected path/symbol substrings for deterministic ground truth.

Prompts must not contain `Prowl`, command names, tool names, `test`, `evaluate`,
`benchmark`, `preferred`, or instructions about how to work.

Include at least five held-out structural prompts so an 80% gate has meaningful
resolution, plus one case for each native-tool control class.

**Step 2: Write failing parser/scorer tests**

Use small representative event fixtures for Claude stream JSON and OMP JSON.
Prove the parser extracts:

- tool name and input;
- `prowl-agent` command calls;
- broad grep/glob/read operations;
- first discovery operation;
- final answer and cited paths;
- elapsed/tool-count/byte totals.

Prove scoring computes medians and gates exactly at 80% Prowl-first and 50%
broad-search reduction. Malformed lines are retained in raw output and reported,
not silently counted as successful trials.

**Step 3: Confirm failure**

```sh
CGO_ENABLED=1 go test -tags sqlite_fts5 ./internal/agenteval
```

**Step 4: Implement the harness**

The command must:

1. prepare a temporary trusted copy of the selected fixture;
2. initialize its Prowl index with AI disabled;
3. remove generated `AGENTS.md`, MCP files, `.claude`, `.omp`, and `.agents`
   routing material while retaining `.prowl`;
4. start one fresh process per prompt with no session persistence;
5. run control and treatment conditions;
6. capture stdout/stderr/event streams verbatim;
7. score them into JSON and a concise table;
8. write only beneath an explicit local output directory.

Claude treatment loads the rendered Prowl plugin with `--plugin-dir`; control
uses an isolated customization configuration without that plugin. Both use
`-p --verbose --output-format stream-json --include-hook-events` and a trusted,
read-only fixture permission policy.

OMP treatment filters to `code-search` and loads the installed Prowl extension;
control uses `--no-skills --no-extensions --no-rules`. Both use fresh
`-p --mode json --no-session` invocations in the fixture. Do not append a system
prompt or otherwise explain the experiment.

The harness should accept client/model/repetition/output flags, but no flag that
changes the natural-language prompt at runtime. Keep subprocess adapters
concrete for these two clients.

**Step 5: Run deterministic tests and commit**

```sh
gofmt -w internal/agenteval/eval.go internal/agenteval/eval_test.go \
  cmd/agent-adoption-eval/main.go
CGO_ENABLED=1 go test -tags sqlite_fts5 ./internal/agenteval
CGO_ENABLED=1 go build -tags sqlite_fts5 ./cmd/agent-adoption-eval

git add internal/agenteval cmd/agent-adoption-eval testdata/agent-adoption
git commit -m "test(agent): measure CLI-first code search"
```

---

## Task 8: Run blind tuning trials and satisfy the held-out gates

**Files:**
- Modify as evidence requires: `skills/code-search/SKILL.md`
- Modify as evidence requires: `skills/native/claude/commands/search.md`
- Modify as evidence requires: `skills/native/claude/agents/code-scout.md`
- Modify as evidence requires: `skills/native/omp/agents/code-scout.md`
- Modify as evidence requires: `skills/native/omp/extensions/prowl-routing.ts`
- Modify as evidence requires: `internal/cli/skills.go`
- Modify matching tests whenever behavior changes
- Local artifacts only: `.prowl/evals/agent-adoption-v0.15.6/**`

**Step 1: Rebuild and reinstall the candidate**

Build the release-flags local binary again, run `prowl-agent skills` in a
supervised PTY, approve the reviewed update, restart/reload both clients, and run:

```sh
prowl-agent doctor --integrations --format json
```

Expected: Claude and OMP current, package `v0.15.6`, CLI `v0.15.6`.

**Step 2: Run tuning cases only**

Run fresh control and treatment sessions for both clients. Use multiple
independent sessions, one neutral prompt each. Do not tell any subject it is a
test or name Prowl in the prompt.

Store raw events and reports under:

```text
.prowl/evals/agent-adoption-v0.15.6/tuning/
```

**Step 3: Diagnose actual misses**

For every treatment miss, classify the first failure only:

- skill not discovered;
- description did not trigger;
- command/scout not selected;
- advisory not delivered;
- Prowl called after a broad search;
- Prowl called incorrectly for a literal/filename control;
- answer wrong despite correct routing.

Fix the earliest broken layer. Do not add more prose blindly and do not block
native tools.

**Step 4: Iterate with fresh tuning sessions**

After each change:

1. update/extend a deterministic test for the changed contract;
2. run its expected failure;
3. implement the smallest wording/classifier/package fix;
4. run the targeted test;
5. rebuild/install/reload;
6. rerun fresh tuning sessions.

Stop tuning only when both clients meet at least 80% Prowl-first structural
routing, preserve all controls, and treatment broad-search median is at least
50% below control.

**Step 5: Commit the evidence-driven tuning change**

Use a concrete message describing the actual fix, for example:

```sh
git add skills internal/cli
git commit -m "fix(skills): sharpen structural search routing"
```

Do not commit if no source changed.

**Step 6: Run held-out cases once**

Write results under:

```text
.prowl/evals/agent-adoption-v0.15.6/held-out/
```

Acceptance:

- at least 80% of structural treatment sessions call Prowl before broad
  grep/glob/whole-file read;
- median broad search calls fall by at least 50% from control;
- every answer contains its expected ground-truth path/symbol;
- every literal, filename, and known-file control remains native;
- no advisory blocks a call.

If a held-out gate fails, fix the root cause, add unused prompt cases before the
next run, and treat the previous held-out bank as tuning data. Never repeatedly
optimize against the same held-out wording.

---

## Task 9: Update user-facing documentation and release smoke coverage

**Files:**
- Modify: `README.md:80-119,217-246`
- Modify: `CHANGELOG.md:7-10`
- Modify: `scripts/onboarding-smoke.sh:1-60` if project skill assertions changed
- Modify: `scripts/release-smoke.sh:1-40`

**Step 1: Update README after behavior is proven**

Document:

- `prowl-agent skills` as the user-level Claude/OMP installer;
- its preview/default-No/ownership behavior;
- `code-search` and `/prowl:search` natural/explicit entry points;
- CLI as the canonical low-overhead agent path;
- `doctor --integrations` verification;
- MCP as optional compatibility, not preferred routing.

Do not claim the held-out rate unless quoting the actual measured report.

**Step 2: Add the Unreleased changelog entry**

At the top of `### Added`, describe the observable capability package,
ownership-safe installer, non-blocking advisories, health check, and blind
control/treatment evidence. Keep implementation detail subordinate to user
behavior.

**Step 3: Update smoke assertions**

Make onboarding smoke expect `code-search` rather than the removed skill.
Release smoke must prove non-interactive `skills` is read-only under a temporary
home and that the public command exists.

**Step 4: Run focused verification and commit**

```sh
CGO_ENABLED=1 go test -tags sqlite_fts5 ./skills ./internal/setup ./internal/cli
bash scripts/onboarding-smoke.sh

git add README.md CHANGELOG.md scripts
git commit -m "docs: explain CLI-first agent setup"
```

---

## Task 10: Full verification and independent review

**Files:**
- Modify only files required by concrete findings

**Step 1: Format all changed Go files**

Use `gofmt -w` on the exact changed Go paths. Do not reformat unrelated files.

**Step 2: Run the repository's required verification**

```sh
CGO_ENABLED=1 go test -tags sqlite_fts5 ./...
CGO_ENABLED=1 go vet -tags sqlite_fts5 ./...
CGO_ENABLED=1 go build -tags sqlite_fts5 ./cmd/prowl-agent
bash scripts/onboarding-smoke.sh
```

Expected: all commands exit 0.

**Step 3: Run the exact release build and smoke**

```sh
CGO_ENABLED=1 go build -tags sqlite_fts5 -trimpath \
  -ldflags "-s -w -X main.version=v0.15.6" \
  -o /home/nero/Work/prowl-agent/bin/prowl-agent ./cmd/prowl-agent
shasum -a 256 /home/nero/Work/prowl-agent/bin/prowl-agent \
  > /home/nero/Work/prowl-agent/bin/prowl-agent.sha256
scripts/release-smoke.sh \
  /home/nero/Work/prowl-agent/bin/prowl-agent \
  /home/nero/Work/prowl-agent/bin/prowl-agent.sha256
```

Expected: smoke passes and binary reports `v0.15.6`.

**Step 4: Smoke actual fresh client surfaces**

- Claude: start a fresh session with the installed plugin; verify the plugin,
  `/prowl:search`, `code-scout`, and hook are discovered. Run one neutral
  structural prompt and inspect its event stream.
- OMP: start a fresh session; verify `code-search`, `code-scout`, and the
  extension are discovered. Run one neutral structural prompt and inspect its
  event stream.
- Run `prowl-agent doctor --integrations --format json` and retain its output.

**Step 5: Request independent review**

Use `requesting-code-review` with the approved specification and this plan.
Request correctness, security, ownership-safety, cross-platform path handling,
hook non-blocking behavior, and behavioral-evaluation validity. The reviewer is
read-only and must not commit.

**Step 6: Resolve every confirmed finding**

For each valid finding, add or adjust the narrow failing test, fix the root
cause, rerun the targeted package, then rerun Steps 2-4. Do not accept a review
suggestion merely because it was suggested; use `receiving-code-review` if a
finding is ambiguous or technically questionable.

**Step 7: Commit review fixes, if any**

Use a single concrete message scoped to the actual fixes. No attribution
trailers.

---

## Task 11: Fast-forward `main`, publish stable `v0.15.6`, and install it locally

**Files:**
- No source changes expected
- Replace local artifact: `/home/nero/Work/prowl-agent/bin/prowl-agent`

**Step 1: Use the branch-finishing workflow**

Invoke `finishing-a-development-branch`. Because the user explicitly selected
no pull request, choose local fast-forward integration:

1. verify the isolated branch is fully committed;
2. verify required tests and held-out gates are current;
3. switch the primary worktree to `main`;
4. fast-forward `main` to the feature branch;
5. do not squash away the small single-author commits;
6. do not create a pull request.

The ignored local specification, plan, binaries, and raw eval artifacts must not
enter a commit.

**Step 2: Push directly to main**

```sh
git push origin main
```

Expected: fast-forward push succeeds. Do not add co-author trailers and do not
mention excluded clients in commit messages.

**Step 3: Watch the release workflow**

Find the `build-binary` run for the pushed HEAD and wait for completion:

```sh
gh run list --workflow release.yml --limit 3
gh run watch <run-id> --exit-status
```

Expected: version, platform builds, smoke checks, and stable publication all
succeed.

**Step 4: Verify the published release and checksums**

```sh
gh release view v0.15.6 --json tagName,name,isPrerelease,publishedAt,url
gh release list --limit 2
```

Download the Linux amd64 binary and checksum into a temporary directory, then
run:

```sh
sha256sum -c prowl-agent-linux-amd64.sha256
./prowl-agent-linux-amd64 --version
scripts/release-smoke.sh \
  ./prowl-agent-linux-amd64 ./prowl-agent-linux-amd64.sha256
```

Expected: checksum OK, version `v0.15.6`, release smoke passes, and `v0.15.6` is
the newest stable release.

**Step 5: Replace the local binary from the stable artifact**

Install the verified downloaded artifact over:

```text
/home/nero/Work/prowl-agent/bin/prowl-agent
```

with mode `0755`, then run:

```sh
/home/nero/Work/prowl-agent/bin/prowl-agent --version
/home/nero/Work/prowl-agent/bin/prowl-agent doctor --integrations --format json
```

Expected: `v0.15.6` and current Claude/OMP integration health. This final step
proves the local binary is the published stable artifact, not merely a local
build from equivalent source.

**Step 6: Final evidence summary**

Report only grounded results:

- pushed commit range;
- required test/vet/smoke outputs;
- blind control/treatment metrics for each client;
- integration-health result;
- GitHub release URL and checksum verification;
- final local binary path and version.
