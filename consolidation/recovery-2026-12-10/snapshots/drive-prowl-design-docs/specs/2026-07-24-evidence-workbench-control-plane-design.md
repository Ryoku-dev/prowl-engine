# Evidence Workbench control plane — design

Date: 2026-07-24
Status: approved direction; full-roadmap scope added 2026-07-24; awaiting spec review

## Context

Prowl is evolving from a local knowledge compiler into a knowledge-native local
agent operating system. The canonical implementation contracts are:

- `docs/plans/2026-07-23-prowl-agent-product-evolution.md`
- `docs/plans/2026-07-23-phase-3a-workbench-completion.md`
- `docs/plans/2026-07-23-hermes-inspired-agent-operations-port.md`
- `docs/plans/2026-07-23-product-evolution-handoff.md`

The current branch is `product-evolution` at `c842eee`. This design covers the
entire Phase 0–7 roadmap, not only the next dashboard slice. Execution remains
strictly ordered: Phase 3A A4 → A5 → B1–B7c → C1–C5 → D1–D2, then the bounded
B0 and C0 tracer slices before broader agent and operations work.

The user chose an **Evidence Workbench** visual direction and a **unified local
control plane** product direction. `~/Work` is a read-only validation corpus,
not a request for a public alternate-index-location product mode.

## Goals

1. Deliver a secure embedded local dashboard whose facts are backed by the same
   application services as CLI and MCP.
2. Make the initial dashboard useful for project understanding before it grows
   agent/session/task controls.
3. Preserve strict local-only security and source/data provenance.
4. Validate Prowl against real projects under `~/Work` without modifying those
   project trees.
5. Replace the obsolete installed `~/.local/bin/prowl-agent` only with a
   verified new binary.
6. Complete and independently verify every remaining Phase 0–7 deliverable,
   including release evidence, agent/operations kernels, integrations, memory,
   ecosystem, and broader management surfaces.

## Non-goals

- A remotely reachable dashboard, cloud service, or permanently running daemon.
- Browser-owned domain logic, optimistic lifecycle truth, or persisted bearer
  credentials.
- A user-facing out-of-tree index feature in this delivery. The temporary
  derived-state overlay is validation infrastructure only.
- Skipping the dependency and ownership gates in the canonical plans to make
  the UI appear earlier.

## Current observations

- The current launcher embeds a browser shell but uses one static bearer in the
  URL fragment and prints that URL. A4 must remove that flow.
- `internal/workbench.Service` already has bounded, path-safe `Health` and
  `Brief` projections over `application.Project`.
- The existing `web/src/app/App.tsx` is an intentionally static tracer shell;
  it must not survive as the real Brief implementation.
- The A2 and A3 focused Go gates pass on this host with Go `1.26.5-X:nodwarf5`
  and `CGO_ENABLED=1`.
- The old installed executable at `~/.local/bin/prowl-agent` reports revision
  `5e103fc-5e103fc`, while the source branch has newer A1–A3 work.
- Node `v26.4.0` exposes a disabled process-global Web Storage implementation.
  Vitest's JSDOM global bridge selects it over JSDOM storage unless the test
  environment neutralizes that process-global implementation. The browser
  storage assertion itself is valid and must remain.
- Read-only sandbox probing identified two current gaps: derived databases from
  earlier schemas require write-time migration, and a symlink that resolves to
  an external directory is incorrectly presented to the source reader as a
  candidate file. The corpus harness avoids migration by providing fresh
  temporary derived state; indexing skips unsupported non-file, missing, and
  out-of-root symlink targets before they become source candidates, without
  weakening source confinement.

## Architecture

### Local process boundary

`prowl-agent open` owns one IPv4 loopback listener, project lifecycle, embedded
asset handler, launch handoff, and shutdown. No route binds beyond
`127.0.0.1`. The frontend is a rendering/client layer only; Go application
services own all project, index, context, knowledge, future session, job, and
board truth.

```text
operator
  │
  ├─ prowl-agent open
  │    ├─ Project / query / context / knowledge application services
  │    ├─ loopback-only versioned API
  │    └─ embedded Evidence Workbench assets
  │
  └─ browser
       ├─ one-time bootstrap nonce exchange
       ├─ in-memory API bearer
       └─ server-authoritative snapshots and later scoped event invalidations
```

CLI and MCP use the same application layer. Any fact shown in the workbench
must have an equivalent server projection and, where applicable, CLI/MCP parity
coverage.

### A4 bootstrap authority

A4 creates an explicit bootstrap authority instead of treating a URL token as
an API credential.

- Generate separate 256-bit nonce and bearer values.
- Persist only digests in the authority; never persist raw values.
- The launch fragment contains only the nonce and expires after 60 seconds.
- `POST /api/v1/auth/bootstrap` requires the exact expected Host and Origin,
  rejects cross-site fetches, and consumes a matching nonce atomically before
  returning a distinct bearer.
- Every API route other than bootstrap requires the minted bearer.
- Frontend code synchronously removes the fragment before the first await,
  exchanges the nonce, and retains the bearer only in module memory.
- The shared `apiFetch` accepts only normalized same-origin `/api/v1/` paths
  and uses `redirect: "error"` when it attaches authorization.
- Automatic and non-TTY output is redacted. `--no-browser` writes a generated
  `0700` handoff directory containing an exclusive `0600` one-time handoff
  file. Interactive reveal requires both stdin and stderr TTYs.

The static `APIOptions.Token` construction and all static-token fallbacks are
removed in the same cutover.

### Evidence Workbench

The visual language is a calm, high-contrast evidence workbench rather than an
operations-heavy dashboard.

The initial real screen is Home / Brief. It renders the existing bounded Brief
projection with explicit bootstrapping, loading, initializing, empty, error,
and populated states. A populated Brief exposes only server-derived data:
workspace identity, freshness, knowledge health, overview counts/domains,
entrypoints, capabilities, and source-backed hotspot or navigation affordances.

The shell maintains stable hierarchy and keyboard access:

- a compact persistent navigation area;
- a narrative primary Brief explaining purpose and current state;
- source/evidence panels carrying visible provenance and freshness labels;
- compact health/status treatment where text and iconography supplement color;
- responsive behavior at desktop, tablet, narrow mobile, 200% zoom, and
  reduced-motion settings.

Later workbench views preserve this grammar:

1. Explore presents project → domain → flow → file/symbol/concept hierarchy.
2. Context Lens displays exactly what an AI receives, including citations and
   omitted/selection reasons.
3. Impact, Knowledge, Timeline, and Setup expose their canonical services.
4. Session, task, board, and review surfaces arrive only after the Phase 3A
   knowledge workbench and bounded B0/C0 kernels prove their contracts.

No UI uses placeholder production facts or reimplements server domain rules.

## Read-only corpus validation

The validation harness treats `/home/nero/Work` as immutable. It uses a mount
sandbox that makes project source read-only and overlays a temporary `.prowl`
directory at the selected project path. The overlay is discarded after each
run. It permits indexing the real source content while all derived DB, WAL,
cache, and migration writes stay outside the user project.

The corpus is exercised incrementally:

- small native project: `livewall-poc`;
- Go/configuration projects with existing Prowl metadata: `glazepkg` and
  `ryoku-arch`;
- TypeScript/Electron or web project: `ryomotion` or `ryoku-site`;
- larger desktop/QML/configuration project: `ryoku-arch`.

Tests record source language mix, candidate size behavior, source-symlink
handling, index/query result, bounded-startup classification, and any
intentional phase limitation. They do not mutate `~/Work`, network, user source
files, or existing `.prowl` data.

## Symlink handling

The index walk must distinguish an entry's name from its target type before
presenting it as a source candidate. A symlink resolving to a directory, special
file, missing target, or out-of-root target is skipped and never opened as a
source file. Supported in-root regular-file symlinks retain the existing
canonical-signature contract. Tests cover both ordinary and bounded walker
paths, including an external directory target modeled on the corpus failure.

## Test-environment compatibility

The Vitest harness must restore browser-accurate JSDOM Web Storage when Node's
experimental process-global Web Storage is enabled but unconfigured. The
correction belongs in test setup/configuration, not application auth code. It
must preserve the existing assertion that Prowl does not persist credentials in
local or session storage and work across the declared Node 20/22 support range
and the host Node 26 runtime.

## Full roadmap completion

The user explicitly requires completion of the original Phase 0–7 plan. The
evidence workbench is the first unfinished connected slice, not the whole
objective. Completion requires each phase's exact plan gate and an
implementation/verification audit; an earlier handoff claim is evidence, not a
substitute for current verification.

1. **Phase 0 — release and distribution:** obtain the required eligible
   five-target workflow evidence, artifact/checksum verification, and recorded
   smoke results.
2. **Phases 1–2 — knowledge and retrieval foundation:** re-audit their
   completed contracts against current source and integration gates before final
   closure.
3. **Phase 3A — real knowledge workbench:** complete A4 through D2 in their
   specified order, including security, actual views, jobs/events/export,
   localization, accessibility, visual regression, and compiled-binary
   requirements acceptance.
4. **Phase 3B0 — bounded agent-kernel tracer:** deliver the immutable profile,
   one resumable session, read-only toolset, frozen exposure semantics, scoped
   operations event stream, and kill/restart oracle.
5. **Phase 3C0 — bounded Kanban/live-operations tracer:** deliver one board,
   task/run/review lifecycle, native worker, scoped stream, and crash/restart
   acceptance.
6. **Phase 3B and 3C breadth:** extend the proven kernels with provider-neutral
   sessions, toolsets, skills, approvals, memory policies, durable taskboard,
   dispatcher, runners, attachments, automation, and their shared API/CLI/UI
   surfaces.
7. **Phase 3C1:** implement the selected pinned Kanban behavior only after the
   shared kernels are accepted.
8. **Phase 4:** pass the `bridge --stdio` v1 compatibility gate before the
   Obsidian integration.
9. **Phase 5:** complete memory, recovery, research, automation, cron/webhook,
   privacy, retention, and gardening contracts.
10. **Phase 6:** complete traceability, multilingual maturity, adapters, plugin
    SDK/catalog, and the scoped workspace ecosystem.
11. **Phase 7:** complete the selected broader Hermes-parity management
    surfaces after the stable shared contracts exist.
12. **Final closure:** run cross-phase security, concurrency, migration,
    performance, browser, plugin, and requirement-by-requirement audits before
    calling the roadmap complete.

## Verification and release

Every task follows RED → focused GREEN → integration verification. A4 and A5
run their exact plan gates, then the full tagged Go suite, race suite where
required, vet, module verification, frontend typecheck/unit/build/Playwright,
and deterministic committed-bundle comparison.

The final release replacement sequence is:

1. Build a candidate outside the installed target.
2. Run all required source, browser, compiled-binary, and read-only corpus
   gates against that candidate.
3. Install it to a new temporary file in `~/.local/bin` with executable mode.
4. Atomically replace `~/.local/bin/prowl-agent`; never delete the old binary
   before the candidate is accepted.
5. Verify the resolved PATH executable, version/build identity, normal CLI
   invocation, and local workbench launch.
6. Remove only temporary candidate and corpus-overlay artifacts after the
   replacement succeeds.

## Risks and constraints

- A4 is security-critical; no legacy bearer fallback or static launch-token
  compatibility path may remain.
- A5 owns the first real compiled-binary browser acceptance and bundle
  regeneration; it cannot be declared complete from source-only tests.
- Workbench source snapshots must preserve root confinement, bounded reads,
  symlink resistance, and cancellation. Fixing the corpus failure must not
  silently broaden allowed symlink targets.
- Node runtime changes must not turn the test suite's no-storage check into a
  weaker assertion.
- The old Prowl index schemas in `~/Work` are evidence of backward-compatibility
  migration behavior, not permission to migrate user data during read-only
  validation.
