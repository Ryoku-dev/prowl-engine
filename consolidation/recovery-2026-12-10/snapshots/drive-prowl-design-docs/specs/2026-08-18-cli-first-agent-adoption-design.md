# CLI-first agent adoption: design

Prowl already answers repository questions with smaller, cited context than broad
filesystem search. The remaining failure is adoption: coding agents often reach
for familiar grep, glob, and whole-file reads even when Prowl is installed. This
design makes repository code search an agent-native capability while retaining
the `prowl-agent` CLI as the one execution path.

The design is informed by CodeRabbit's effective packaging pattern: a generic
task-named skill, an explicit native command, a specialist agent, and a safe
user-level installer. It deliberately does not copy CodeRabbit's cloud runtime;
Prowl stays local, offline, and release-matched.

## Problem

The current integration has five routing weaknesses:

1. Prowl may not be connected to the active client even though project files say
   to use it.
2. MCP discovery can hide server instructions and detailed tool descriptions
   until after the model has already selected a familiar filesystem tool.
3. Existing MCP names such as `search-context` and `find` are ambiguous when
   only names are initially visible.
4. The current `prowl-repo-exploration` skill asks the model to choose between
   MCP and CLI transports and is named after the product workflow rather than
   the user's task.
5. Setup writes project-scoped guidance, but there is no first-party user-level
   capability installer or behavioral test showing that an unaware agent
   actually chooses Prowl.

The executable name is not the primary problem. Renaming it to `prowl` would
also collide with an existing terminal product aimed at coding agents.

## Goals

- Make Prowl the first choice for semantic and structural repository questions.
- Preserve grep for exact literal or regex scans, glob for filename patterns,
  and direct reads for already-located files and ranges.
- Give Claude and OMP native entry points without making MCP a prerequisite.
- Provide one generic, standards-compatible `code-search` skill.
- Install and update user-level capability assets without overwriting local
  edits or assets owned by another installer.
- Measure real tool choice with blind, fresh agent sessions and tune until the
  held-out adoption gate passes.
- Release and locally install the result as `v0.15.6`.

## Non-goals

- Renaming the `prowl-agent` executable or adding a `prowl` alias.
- Removing or expanding the MCP surface.
- Blocking grep, glob, or whole-file reads.
- Adding a model, daemon, network service, cloud telemetry, or runtime download.
- Shipping native integrations for every coding client in this release.
- Treating the presence of an instruction file as evidence of adoption.

## Requirements

- **R1 Version before testing.** The first implementation change sets the source
  version to `v0.15.6`, then builds and installs a local release-flags binary.
  No baseline, integration, or behavioral test runs before that binary reports
  `v0.15.6`.
- **R2 One CLI workflow.** Agent-facing instructions invoke `prowl-agent`
  commands directly. They do not ask the model to choose between CLI and MCP.
- **R3 Generic routing skill.** `code-search` automatically applies to repository
  discovery, explanation, navigation, and change-impact tasks. It states the
  boundary between Prowl and native literal/filename tools near the start.
- **R4 Native packages.** Claude receives `/prowl:search`, a `code-scout`
  subagent, and a non-blocking search advisory. OMP receives the same skill, an
  OMP-native `code-scout`, and an equivalent non-blocking advisory.
- **R5 Safe user installer.** `prowl-agent skills` detects installed supported
  clients, previews exact actions, defaults confirmation to No, and never
  writes from a non-interactive invocation.
- **R6 Ownership preservation.** Missing files may be installed and unchanged
  Prowl-managed files may be updated. Modified, external, ambiguous, duplicate,
  or unverifiable files must be left unchanged and reported.
- **R7 Clean migration.** An unchanged Prowl-managed
  `prowl-repo-exploration` skill is removed when `code-search` is installed. A
  modified legacy copy is preserved and reported as a conflict.
- **R8 Health visibility.** Doctor output reports client detection, expected
  destinations, asset ownership/version, missing or conflicted files, CLI path
  and version, and whether a fresh client session is required.
- **R9 Blind evidence.** Fresh agent trials receive ordinary repository
  questions without any mention of Prowl, tools, evaluation, or expected
  behavior. Raw transcripts and aggregate metrics are retained.
- **R10 Release discipline.** Commits are single-authored, no pull request is
  created, the completed branch is pushed directly to `main`, the stable
  `v0.15.6` release and checksums are verified, and the local binary is finally
  replaced from the stable release artifact.

## Canonical routing contract

The skill and every native entry point use the same compact policy:

| Question | First command |
|---|---|
| Map an unfamiliar repository | `prowl-agent overview` |
| Locate a feature or concept | `prowl-agent search "<question>"` |
| Locate a named symbol | `prowl-agent find <name>` |
| Read a symbol definition | `prowl-agent def <name-or-id>` |
| Inspect one file's structure | `prowl-agent outline <path>` |
| Trace symbol use | `prowl-agent references <name-or-id>` |
| Estimate change blast radius | `prowl-agent impact <path>` |
| Resume or inspect current changes | `prowl-agent wip` / `changed` |
| Read a located bounded range | `prowl-agent peek <file:start-end>` |
| Find an exact literal or regex | native grep in a bounded scope |
| Match filenames | native glob |

For semantic or structural questions, the first discovery operation must be a
Prowl command. Native grep and glob remain correct when the task itself is an
exact literal, regex, or filename-pattern lookup. The skill must be short enough
that this decision table and its trigger language are not diluted by a command
catalog.

## Capability package

### Portable skill

`skills/code-search/SKILL.md` is the canonical workflow. Its frontmatter uses the
generic name and a trigger-rich description so models can select it from
metadata alone. The body:

- starts with the routing boundary;
- gives one command per question type;
- requires bounded follow-up reads;
- says that Prowl reindexes changed files before queries;
- omits MCP transport choice and product marketing;
- remains valid under the Agent Skills layout for third-party installers.

The old bundled `prowl-repo-exploration` skill is removed in the clean cutover;
all installer expectations and tests migrate to `code-search`.

### Claude package

Claude receives user-level assets with these logical components:

- the generic `code-search` skill for automatic model invocation;
- a namespaced `/prowl:search` command for explicit invocation;
- a read-only `code-scout` agent whose allowed workflow is Prowl commands plus
  bounded reads, with no broad grep or glob;
- a plugin-owned `PreToolUse` hook matching `Grep`, `Glob`, and relevant `Bash`
  searches.

The hook is advisory. It never denies or rewrites a tool call. For a broad
filesystem search it returns `hookSpecificOutput.additionalContext` explaining
that structural discovery should start with the applicable Prowl command and
that exact literal/regex or filename work may continue natively. Hook input is
parsed by a hidden `prowl-agent` helper rather than interpolated into a shell or
requiring `jq`.

### OMP package

OMP receives:

- `~/.omp/agent/skills/code-search/SKILL.md`;
- `~/.omp/agent/agents/code-scout.md` using OMP's native agent schema and a
  read-only tool contract;
- a user extension under `~/.omp/agent/extensions/` that appends the same
  advisory to results from broad `grep`, `glob`, or equivalent shell searches.

The extension does not block or mutate the search input. OMP's native provider
wins any same-name third-party skill by documented precedence.

## Installer and ownership model

`prowl-agent skills` is intentionally small and predictable:

1. Detect Claude and OMP from their user configuration directories or launchers
   on `PATH`.
2. Load release-matched assets embedded in the binary.
3. Compare each destination with the install-state manifest and embedded asset
   digest.
4. Print planned installs, updates, removals, unchanged files, and conflicts.
5. In an interactive terminal, ask once for confirmation with No as the default.
6. Apply only the safe actions transactionally, then print restart and health
   instructions.

There are no flags or subcommands that bypass confirmation. A non-interactive
run prints the plan and writes nothing. This makes accidental writes from an
agent or CI impossible.

The state manifest lives in the platform user-state directory and records:

- schema version;
- Prowl asset/package version;
- destination path;
- asset identifier;
- checksum of the exact installed bytes.

A path is updateable only when its current bytes match the checksum that Prowl
previously recorded. Missing state, a checksum mismatch, an unexpected file
type, or ownership by another installer produces a conflict rather than a
write. Parent directories are created only for accepted actions. Existing
configuration is merged through the repository's current safe setup machinery;
it is never replaced wholesale.

## Integration health

Doctor gains an integration-health section. It distinguishes:

- client absent;
- client detected but assets missing;
- installed and current;
- installed but stale;
- locally modified/conflicted;
- CLI missing from the client's `PATH`;
- CLI version different from the asset package;
- installed correctly but requiring a fresh session or reload.

Health output is available in the existing human and machine-readable formats
so tests and support tooling inspect the same state users see.

## Blind behavioral evaluation

### Isolation

The evaluation harness creates fresh client configuration roots and fresh
sessions. Fixture repositories are indexed, then generated `AGENTS.md`, MCP
configuration, and other project-specific Prowl instructions are removed. The
capability package is therefore the only treatment signal.

Control sessions omit the package. Treatment sessions install the package being
tested. Every prompt is a normal developer request and contains no reference to
Prowl, preferred tools, evaluation, expected behavior, or monitoring.

### Prompt classes

The bank contains separate tuning and held-out cases for:

- semantic feature location;
- subsystem explanation;
- named-symbol and caller tracing;
- change-impact analysis;
- exact literal or regex lookup controls;
- filename-pattern controls;
- direct known-file read controls.

Ground truth is computed before trials with deterministic repository queries.
No held-out wording is used to tune skill or advisory text.

### Evidence

For each fresh session, retain the raw event stream and derive:

- first discovery operation;
- all `prowl-agent`, broad search, glob, and whole-file read operations;
- correctness against ground truth;
- citation quality;
- tool-call count;
- returned bytes;
- elapsed time.

The harness writes machine-readable JSON and a concise comparison table. Agent
prompts and model outputs remain local.

### Acceptance gates

The release candidate passes only when:

1. At least 80% of held-out structural trials invoke Prowl before any broad
   grep, glob, or whole-file read.
2. Median broad filesystem-search calls fall by at least 50% versus control.
3. Every held-out answer remains correct against its deterministic ground truth.
4. Literal, regex, filename, and known-file controls remain native-tool tasks;
   no advisory blocks them.
5. Fresh Claude and OMP sessions both pass integration health checks.

If tuning fails, change the trigger description, command wording, scout
contract, or advisory classification, reinstall, and run fresh tuning sessions.
Do not satisfy the gate by blocking filesystem tools. Run the held-out bank only
after tuning passes.

## Test strategy

After the `v0.15.6` version gate and local build:

- write failing tests first for skill contents and clean migration;
- test installer planning, ownership, conflicts, non-interactive refusal, and
  transactional application with temporary home/state directories;
- test Claude hook JSON for broad searches, exact controls, malformed input, and
  its non-blocking contract;
- test OMP asset structure and advisory classification deterministically;
- test doctor output in human and JSON formats;
- run the blind harness separately from deterministic CI tests;
- run targeted package tests, then the full suite and release smoke script;
- obtain an independent correctness review before delivery.

## Release sequence

1. Change the source version to `v0.15.6`.
2. Build with the exact release workflow flags and install the local binary.
3. Verify the local binary reports `v0.15.6`; only then begin tests.
4. Implement and tune in small, single-author commits without co-author trailers.
5. Run deterministic verification, blind held-out trials, and independent review.
6. Fast-forward the completed work to local `main` and push directly; do not open
   a pull request.
7. Verify the GitHub workflow publishes `v0.15.6` as latest and refreshes the
   stable channel with matching checksums.
8. Install the stable release artifact over the local binary and verify its
   checksum and reported version.
