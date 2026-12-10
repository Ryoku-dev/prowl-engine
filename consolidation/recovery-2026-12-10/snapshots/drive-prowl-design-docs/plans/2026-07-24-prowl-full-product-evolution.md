# Prowl Full Product Evolution Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Complete and independently verify the original Prowl Phase 0–7 roadmap, culminating in a secure Evidence Workbench, unified local agent control plane, read-only real-project corpus acceptance, and replacement of the obsolete installed binary.

**Architecture:** Prowl remains one Go binary with a loopback-only embedded web workbench. Go application services remain authoritative for all project, agent, event, board, and automation state; CLI, MCP, browser, plugins, and bridges are adapters over those services. Development is strictly gate-ordered: evidence workbench first, bounded agent and board tracers second, then breadth and ecosystem surfaces.

**Tech Stack:** Go 1.26 with SQLite/FTS5 and Tree-sitter; Preact, TypeScript, Vite, Vitest, Playwright, Axe; embedded Go assets; GitHub Actions; Bubblewrap read-only corpus sandbox.

## Global Constraints

- Use `CGO_ENABLED=1` and `-tags sqlite_fts5` for every SQLite-backed Go gate.
- Preserve IPv4 loopback-only binding, exact Host/Origin/fetch-site checks, and no permissive CORS.
- A launch fragment contains only a 60-second single-use bootstrap nonce; API bearers never reach URLs, storage, logs, events, exports, or ordinary stdout.
- Prowl's application layer is the only authority for domain state; frontend code does not recreate domain rules or durable lifecycle truth.
- Keep canonical accepted knowledge in Markdown/OKF; `.prowl/index.db` remains derived state.
- Keep root confinement, bounded reads, cancellation, symlink resistance, conflict-safe knowledge writes, and observable rollback failure.
- Use the exact task ownership/seam serialization in `docs/plans/2026-07-23-phase-3a-workbench-completion.md`.
- The Hermes evidence pin is `NousResearch/hermes-agent@c4f5a45d5d9903998fb318ac6f3c5e6623e60445`; implement behavior clean-room unless an adapted file carries the upstream MIT attribution.
- Treat `/home/nero/Work` as read-only validation input. A temporary mounted `.prowl` overlay may hold only derived validation state outside user projects.
- Preserve declared Node 20/22 compatibility while making Vitest/JSDOM reliable on host Node 26.
- Do not replace `~/.local/bin/prowl-agent` until source, compiled-binary, browser, corpus, and release gates pass.

---

## File and subsystem map

| Area | Existing authority | Planned additions / ownership |
| --- | --- | --- |
| Application project | `internal/application/project.go` | A3/C2 serialized handoffs only; later operations and board runtime composition |
| Workbench API | `internal/workbench/api.go` | A4 bootstrap, B6 read/mutation routes, C3 events/jobs, C5 export, then B0/C0 adapters in sequence |
| Launch and handler | `internal/cli/open.go`, `internal/workbench/handler.go` | A4 handoff, C2 startup job handoff, B0/C0 runtime composition |
| Frontend security | `web/src/transport/auth.ts`, `web/src/main.tsx` | A4 owns bootstrap; `web/src/transport/api.ts` is its authenticated client seam |
| Frontend shell | `web/src/app/App.tsx`, `web/src/styles.css` | A4, B7, C4, D1, B0.6b, and C0.5a serialize modifications |
| Events and jobs | `internal/events/**`, `internal/jobs/**` | C1 defines generic cursor/outbox/broker; C2 owns durable project jobs |
| Agent kernel | `internal/operations/**`, `internal/profile/**`, `internal/session/**`, `internal/agent/**`, `internal/toolruntime/**`, `internal/skill/**` | B0 proves minimal contracts before breadth |
| Board kernel | `internal/taskboard/**`, `internal/runner/**`, `internal/dispatcher/**` | C0 proves board/worker contracts before breadth |
| Bridge/ecosystem | `internal/bridge/**`, `integrations/obsidian/**`, plugin/adaptor packages | Phase 4 onward only after stable kernels |
| Validation | `web/e2e/**`, `testdata/workbench/**`, `docs/verification/**` | compiled binary, visual/accessibility, corpus, and phase ledgers |

## Task 1: Establish the reproducible program baseline

**Files:**
- Read: all four canonical plan/handoff documents.
- Create: `docs/verification/full-roadmap-ledger.md` once Phase 0 evidence is recorded.
- Modify: `docs/plans/2026-07-23-product-evolution-handoff.md` only for an evidence-backed checkpoint handoff.

**Interfaces:**
- Consumes: current `product-evolution` source and plan task IDs.
- Produces: a ledger row for every Phase 0–7 gate with command, fixture, timestamp, result, artifacts, volatile exclusions, and review disposition.

- [ ] **Step 1: Capture a clean source baseline.**

Run:
```sh
git status --short --branch
git log -5 --oneline --decorate
git diff --check
```

Expected: source changes are understood before any task changes ownership seams.

- [ ] **Step 2: Run the current A2/A3 focused baseline gates.**

Run:
```sh
CGO_ENABLED=1 go test -race -tags sqlite_fts5 ./internal/workbench ./internal/query ./internal/store ./internal/knowledge -run 'Test(Brief|API|Projection|MalformedResourceVersion|IdentifierValidation|SuccessWriter|ErrorWriter|Overview|RepositoryList|RepositoryRootSwap)' -count=1
CGO_ENABLED=1 go test -race -tags sqlite_fts5 ./internal/cli ./internal/application ./internal/config ./internal/index ./internal/store ./internal/workspace ./internal/knowledge -run 'Test(OpenCommand|StartupFreshness|OpenProjectClose|LoadContext|OpenContext|ResolveContext|RepositoryListContextBoundedRejectsFIFO|.*Candidate)' -count=1
```

Expected: both commands pass before A4 begins.

- [ ] **Step 3: Create the verification ledger only after an observed gate.**

Record the exact command, fixture, observed output, changed paths, required review, and the phase/task ID. Do not fill unobserved cells.

- [ ] **Step 4: Commit the observed ledger checkpoint.**

```sh
git add docs/verification/full-roadmap-ledger.md docs/plans/2026-07-23-product-evolution-handoff.md
git commit -m "docs(verification): record roadmap baseline"
```

## Task 2: Close Phase 0 release and distribution evidence

**Files:**
- Modify: `.github/workflows/release.yml`.
- Create: `scripts/release-smoke.sh`, `scripts/release-smoke.ps1`.
- Read/verify: `install.sh`, `install.ps1`, `scripts/onboarding-smoke.sh`.
- Modify: `docs/verification/full-roadmap-ledger.md` with workflow run URLs, matrix results, checksums, artifact names, and smoke output.

**Interfaces:**
- Consumes: native hosted runners and the five release target tuples.
- Produces: `prowl-agent-linux-{amd64,arm64}`, `prowl-agent-darwin-{amd64,arm64}`, and `prowl-agent-windows-amd64.exe`, each with a matching SHA-256 file.

- [ ] **Step 1: Preserve the Phase 0 workflow regression.**

Run:
```sh
gh workflow view build-binary --yaml
```

Expected: the current workflow exposes only the Linux amd64 job, proving that the Phase 0 matrix requirement is not currently satisfied.

- [ ] **Step 2: Replace the single build job with a five-target native matrix and one serialized publisher.**

The matrix has these exact native tuples:

```yaml
- { runner: ubuntu-latest, target: linux-amd64, output: prowl-agent-linux-amd64 }
- { runner: ubuntu-24.04-arm, target: linux-arm64, output: prowl-agent-linux-arm64 }
- { runner: macos-13, target: darwin-amd64, output: prowl-agent-darwin-amd64 }
- { runner: macos-14, target: darwin-arm64, output: prowl-agent-darwin-arm64 }
- { runner: windows-latest, target: windows-amd64, output: prowl-agent-windows-amd64.exe }
```

Each matrix job checks out the source, installs the Go version in `go.mod`, runs
`CGO_ENABLED=1 go test -tags sqlite_fts5 ./...`, builds its native output with
`-trimpath` and the embedded version, produces a SHA-256 file, runs the
platform-local release smoke script, and uploads both files as one named
workflow artifact. A separate non-matrix publisher downloads all artifacts and
creates only the nightly main release or a versioned tag release; manual and
feature-branch dispatches never publish.

- [ ] **Step 3: Add native release smoke scripts.**

`scripts/release-smoke.sh` accepts a binary path and runs it in a temporary
workspace through `init --dry-run --json`, `init --no-ai --no-input --json`,
`overview --format json`, `status --json`, and integration removal. 
`scripts/release-smoke.ps1` performs the same lifecycle using PowerShell paths
and JSON parsing. Both scripts verify a checksum before executing a downloaded
artifact; CI may pass the just-built artifact and its checksum file.

- [ ] **Step 4: Run local Linux smoke and static workflow checks before push.**

Run:
```sh
CGO_ENABLED=1 go build -tags sqlite_fts5 -o /tmp/prowl-release-smoke ./cmd/prowl-agent
sha256sum /tmp/prowl-release-smoke > /tmp/prowl-release-smoke.sha256
scripts/release-smoke.sh /tmp/prowl-release-smoke /tmp/prowl-release-smoke.sha256
gh workflow view build-binary --yaml
```

Expected: local smoke passes and the workflow contains all five target output
names plus a publisher that cannot run on an ordinary feature-branch dispatch.

- [ ] **Step 5: Commit, push the workflow branch, and execute an eligible non-publishing matrix run.**

Run:
```sh
git add .github/workflows/release.yml scripts/release-smoke.sh scripts/release-smoke.ps1
git commit -m "ci: build five native release targets"
git push --set-upstream origin prowl-full-evolution
gh workflow run build-binary --ref prowl-full-evolution
gh run list --workflow build-binary --branch prowl-full-evolution --limit 1
```

Expected: one run covers all five target jobs, uploads all ten artifact/checksum
files, and does not publish a release from the feature branch.

- [ ] **Step 6: Download, verify, and record observed matrix evidence.**

Download artifacts from the passed run, verify their checksums, record each
runner target, artifact name, checksum, smoke result, run URL, and non-publish
condition in the ledger.

- [ ] **Step 7: Commit release evidence.**

```sh
git add docs/verification/full-roadmap-ledger.md
git commit -m "docs(release): record phase zero matrix evidence"
```

## Task 3: Re-audit Phase 1 and Phase 2 foundations

**Files:**
- Read: `internal/knowledge/**`, `internal/context/**`, `internal/mcp/**`, `internal/query/**`, `internal/capability/**` and their tests.
- Modify: `docs/verification/full-roadmap-ledger.md` only for evidence and review disposition.

**Interfaces:**
- Consumes: canonical Markdown/OKF and `prowl.context/v1` contracts.
- Produces: current proof that Phases 1–2 retain their asserted portability, citation, freshness, and deterministic behavior.

- [ ] **Step 1: Enumerate every Phase 1/2 exit criterion against its test or executable command.**

Use the Phase 1/2 sections of `2026-07-23-prowl-agent-product-evolution.md`; record one ledger row per criterion.

- [ ] **Step 2: Run knowledge migration, rollback, unknown-field, stale-anchor, and proposal review gates.**

Run:
```sh
CGO_ENABLED=1 go test -race -tags sqlite_fts5 ./internal/knowledge ./internal/store -count=1
```

Expected: accepted knowledge remains recoverable after derived-index deletion and rollback tests pass.

- [ ] **Step 3: Run context/MCP parity and deterministic no-model gates.**

Run:
```sh
CGO_ENABLED=1 go test -race -tags sqlite_fts5 ./internal/context ./internal/query ./internal/mcp ./internal/capability -count=1
```

Expected: canonical packets explain selection, freshness, citations, and omissions without requiring a provider.

- [ ] **Step 4: Commit audited evidence.**

```sh
git add docs/verification/full-roadmap-ledger.md
git commit -m "docs(verification): audit knowledge and context foundations"
```

## Task 4: Repair validation infrastructure before workbench expansion

**Files:**
- Create: `web/src/test/jsdom-storage.ts`.
- Create: `internal/index/walk_test.go` for ordinary and bounded candidate classification regressions.
- Create: `scripts/read-only-corpus-smoke.sh`.
- Modify: `web/vite.config.ts`; `web/src/transport/auth.test.ts`; `internal/index/walk.go`; `internal/index/index_test.go`; `docs/verification/full-roadmap-ledger.md`.

**Interfaces:**
- Consumes: Node's optional global Web Storage, Vitest JSDOM, `fs.DirEntry`, `os.Root`, `boundedio.OpenRegular`, and Bubblewrap.
- Produces: a JSDOM-backed `window.localStorage` in tests, safe non-regular/out-of-root symlink filtering in both walk paths, and a no-write corpus harness.

- [ ] **Step 1: Preserve failing regressions.**

Add tests that demonstrate:

```ts
expect(window.localStorage.length).toBe(0)
```

under host Node 26 without requiring a user-specific `NODE_OPTIONS`, and Go tests for a candidate symlink resolving to an external directory, an external regular file, a missing target, and an in-root regular file.

- [ ] **Step 2: Run the focused tests and observe expected failure.**

Run:
```sh
cd web && npm test -- --run src/transport/auth.test.ts
cd .. && CGO_ENABLED=1 go test -tags sqlite_fts5 ./internal/index -run 'Test.*Symlink' -count=1
```

Expected: the current Node storage collision and directory-symlink indexing failure reproduce.

- [ ] **Step 3: Implement the smallest test-only JSDOM storage adapter and shared candidate classifier.**

The adapter must expose JSDOM storage to tests without changing production bearer behavior. The classifier must use post-open target metadata: only regular in-root targets proceed; directory, special, missing, and out-of-root symlink targets are skipped before source-candidate counting; candidate caps apply only to accepted source candidates.

- [ ] **Step 4: Verify focused and corpus-overlay paths.**

Run:
```sh
cd web && npm test -- --run src/transport/auth.test.ts src/app/App.test.tsx
cd .. && CGO_ENABLED=1 go test -race -tags sqlite_fts5 ./internal/index ./internal/cli ./internal/application -run 'Test(.*Symlink|StartupFreshness|OpenCommand)' -count=1
scripts/read-only-corpus-smoke.sh /home/nero/Work/livewall-poc
```

Expected: no source or existing `.prowl` path under the supplied corpus is written; symlink candidates do not strand indexing.

- [ ] **Step 5: Commit validation infrastructure.**

```sh
git add web/vite.config.ts web/src/test internal/index scripts/read-only-corpus-smoke.sh testdata
git commit -m "test: harden workbench validation harness"
```

## Task 5: Implement Phase 3A A4 secure nonce-to-bearer bootstrap

**Files:**
- Create: `internal/workbench/bootstrap.go`, `internal/workbench/bootstrap_test.go`, `web/src/transport/api.ts`, `web/src/transport/api.test.ts`.
- Modify: `internal/workbench/api.go`, `internal/workbench/api_test.go`, `internal/workbench/handler_test.go`, `internal/cli/open.go`, `internal/cli/open_test.go`, `web/src/transport/auth.ts`, `web/src/transport/auth.test.ts`, `web/src/main.tsx`.

**Interfaces:**
- Consumes: loopback origin from `open.go`, request boundary in `NewAPI`, and module-scoped browser auth state.
- Produces: a bootstrap authority with nonce issuance/consumption, authenticated bearer checking, and `bootstrapWorkbenchSession(): Promise<void>` that completes before `render(<App />)`.

- [ ] **Step 1: Write focused bootstrap regressions before changing auth code.**

Cover nonce replay, expiry, wrong origin, atomically consumed-before-response behavior, nonce-as-bearer denial, distinct minted bearer, no static fallback, redacted non-TTY output, one-time `0600` handoff, and normalized redirect-denying API requests.

- [ ] **Step 2: Observe RED.**

Run:
```sh
CGO_ENABLED=1 go test -race -tags sqlite_fts5 ./internal/workbench ./internal/cli -run 'Test(Bootstrap|Nonce|OpenOutput|BrowserLaunch)' -count=1
cd web && npm test -- --run src/transport/auth.test.ts src/transport/api.test.ts
```

Expected: failures identify the current static fragment-bearer path.

- [ ] **Step 3: Implement authority, API split, launcher handoff, and browser bootstrap.**

`bootstrap.go` owns digest comparison, TTL, atomic consumption, and cleanup. `api.go` allows only the exact bootstrap route through origin checks without a bearer; all other routes require the minted bearer. `open.go` emits redacted ordinary output and creates the protected one-time handoff. `auth.ts` strips a `#nonce=` fragment synchronously and exchanges it; `api.ts` owns authorization-bearing fetches with `redirect: "error"`.

- [ ] **Step 4: Verify GREEN and remove static paths.**

Run the Step 2 commands plus:
```sh
CGO_ENABLED=1 go test -tags sqlite_fts5 ./internal/application ./internal/cli ./internal/mcp ./internal/workbench -run 'TestCLI_MCP_WorkbenchProjectParity|TestBootstrap' -count=1
```

Expected: no source, test, or launch code accepts `APIOptions.Token` static-bearer construction.

- [ ] **Step 5: Commit A4.**

```sh
git add internal/workbench internal/cli/open.go internal/cli/open_test.go web/src/transport web/src/main.tsx
git commit -m "feat(workbench): bootstrap nonce into memory bearer"
```

## Task 6: Implement Phase 3A A5 real Evidence Workbench Brief

**Files:**
- Create: `web/src/features/brief/BriefPage.tsx`, `web/src/features/brief/BriefPage.test.tsx`, `testdata/workbench/go-auth-service/**`.
- Modify: `web/src/app/App.tsx`, `web/src/app/App.test.tsx`, `web/src/styles.css`, `web/e2e/workbench.spec.ts`, `web/playwright.config.ts`.
- Regenerate: `web/dist/**` after all source tests pass.

**Interfaces:**
- Consumes: A4 `apiFetch`, `GET /api/v1/brief` envelope, and `GET /api/v1/health` state.
- Produces: an accessible `BriefPage` that renders bootstrapping/loading/initializing/empty/error/populated server-derived states.

- [ ] **Step 1: Add Brief state and evidence rendering tests.**

Assert workspace name, freshness, knowledge health, overview/entrypoint/capability content, error recovery, and that every action is keyboard reachable. Do not assert implementation CSS text.

- [ ] **Step 2: Run the new UI test to observe RED.**

Run:
```sh
cd web && npm test -- --run src/features/brief/BriefPage.test.tsx src/app/App.test.tsx
```

Expected: current static shell lacks real Brief fetch/state behavior.

- [ ] **Step 3: Implement server-backed Evidence Workbench composition.**

Keep DTO conversion in `web/src/transport` and rendering in `BriefPage`. Retain stable sidebar hierarchy, high-contrast provenance/freshness labels, visible focus, reduced motion, and narrow-width behavior. Do not add client-side project inference.

- [ ] **Step 4: Repair the compiled fixture and prove the vertical path.**

Build the test binary outside the indexed fixture, receive its protected handoff, exchange bootstrap nonce, and assert a canonical source fact across CLI, MCP, API, and UI. Verify Host/Origin/replay/expiry/storage/refresh/accessibility/shutdown cases.

Run:
```sh
cd web && npm run check
cd .. && CGO_ENABLED=1 go test -tags sqlite_fts5 ./... -count=1
git diff --exit-code -- web/dist
```

Expected: the second clean frontend build leaves the committed bundle unchanged.

- [ ] **Step 5: Commit A5.**

```sh
git add web/src web/e2e testdata/workbench/go-auth-service web/dist
git commit -m "feat(workbench): render real evidence brief"
```

## Task 7: Complete Phase 3A Milestone B read and mutation surfaces

**Files:**
- Create B1: `internal/workbench/{explore.go,explore_test.go,source.go,source_test.go}`.
- Create B2: `internal/workbench/{context_lens.go,context_lens_test.go}`, `internal/context/{projection.go,projection_test.go}`.
- Create B3: `internal/workbench/{impact.go,impact_test.go,knowledge.go,knowledge_test.go,timeline.go,timeline_test.go}`.
- Create B4: `internal/workbench/{knowledge_mutation.go,knowledge_mutation_test.go}`.
- Create B5: `internal/setup/{service.go,service_test.go}`, `internal/workbench/{setup.go,setup_test.go}`.
- Modify B6: `internal/workbench/{api.go,api_test.go,service.go,service_test.go}`.
- Create B7 frontend feature directories and modify only the serialized transport/shell files listed in the canonical Phase 3A plan.

**Interfaces:**
- Produces B1 source/tour DTOs; B2 canonical Context Lens packets; B3 bounded read projections; B4 versioned knowledge decisions; B5 reviewed setup plans; B6 central route inventory; B7 typed server-client rendering.

- [ ] **Step 1: Execute B1 through B5 in their dependency order with individual RED/GREEN cycles.**

Run each exact canonical focused command:
```sh
CGO_ENABLED=1 go test -race -tags sqlite_fts5 ./internal/workbench -run 'Test(Explore|GuidedTour|SourcePreview)' -count=1
CGO_ENABLED=1 go test -tags sqlite_fts5 ./internal/context ./internal/cli ./internal/mcp ./internal/workbench -run 'TestCanonicalContextProjection|TestContextLensParity' -count=1
CGO_ENABLED=1 go test -race -tags sqlite_fts5 ./internal/workbench -run 'Test(Impact|KnowledgeRead|Timeline)' -count=1
CGO_ENABLED=1 go test -race -tags sqlite_fts5 ./internal/knowledge ./internal/workbench -run 'Test(ProposalAPI|ExpectedVersion|Rollback|Idempot)' -count=1
CGO_ENABLED=1 go test -race -tags sqlite_fts5 ./internal/setup ./internal/cli ./internal/workbench -run 'TestSetup(Detect|Plan|Apply|Verify|Conflict|Rollback|Audit)' -count=1
```

- [ ] **Step 2: Integrate B6 exactly once.**

Run:
```sh
CGO_ENABLED=1 go test -race -tags sqlite_fts5 ./internal/workbench -run 'Test(RouteInventory|RequestBounds|PrincipalDerivation|MutationAuth)' -count=1
```

Expected: route-method golden, request bounds, version/approval/idempotency checks pass.

- [ ] **Step 3: Implement B7a, B7b, then B7c in serialized frontend order.**

Run:
```sh
cd web && npm test -- --run src/features/explore src/features/context src/features/impact
npm test -- --run src/features/knowledge src/features/timeline src/features/setup
npm test -- --run src/features src/transport/api.test.ts src/app/App.test.tsx && npm run build
```

- [ ] **Step 4: Commit each reviewable B subtask.**

Use commits `feat(workbench): add exploration read models`, `feat(workbench): add knowledge setup workflows`, and `feat(workbench): add workbench analysis views` after their focused gates.

## Task 8: Complete Phase 3A Milestones C and D

**Files:**
- Create C1: `internal/events/{cursor.go,cursor_test.go,outbox.go,outbox_test.go,broker.go,broker_test.go}`.
- Create C2: `internal/jobs/**`, `internal/events/project_jobs.go`, migration/testdata files.
- Create C3: `internal/workbench/{events.go,events_test.go,jobs.go,jobs_test.go}`.
- Create C4: `web/src/transport/events.ts`, `web/src/features/jobs/JobStatus.tsx` and tests.
- Create C5: `internal/workbench/{export.go,export_test.go}`.
- Create D1: `web/src/i18n/**`, corpus fixtures, accessibility and visual browser tests.
- Create D2: `docs/verification/phase-3a-requirements.md`.

**Interfaces:**
- C1 cursor: `{stream_scope, scope_id, epoch, sequence}` with no cross-store total order.
- C2 jobs database: `$XDG_DATA_HOME/prowl-agent/projects/<workspace-id>/jobs.db`.
- C3 authenticated fetch-streamed SSE and bounded job routes.
- C5 offline export with provenance and no secret/API dependencies.

- [ ] **Step 1: Run C1–C5 gates in order.**

Run:
```sh
CGO_ENABLED=1 go test -race -tags sqlite_fts5 ./internal/events -run 'Test(CursorScope|AdapterConformance|ConnectedSubscriberSweep|RetentionReset|SlowSubscriber)' -count=1
CGO_ENABLED=1 go test -race -tags sqlite_fts5 ./internal/jobs ./internal/events ./internal/application ./internal/index ./internal/cli -run 'Test(Job|JobsDBPath|OutboxTransaction|CommitBeforePublish|PublisherWatermark|StartupRefreshJob|OpenStartupJobWiring|Cancel|Restart)' -count=1
CGO_ENABLED=1 go test -race -tags sqlite_fts5 ./internal/workbench ./internal/events ./internal/jobs -run 'Test(SSE|JobRoutes|Reconnect|Shutdown|Redaction)' -count=1
cd web && npm test -- --run src/transport/events.test.ts src/features/jobs/JobStatus.test.tsx src/app/App.test.tsx && npm run build
cd .. && CGO_ENABLED=1 go test -race -tags sqlite_fts5 ./internal/workbench -run 'TestOfflineExport' -count=1
```

- [ ] **Step 2: Add D1 locale/accessibility/visual fixtures and run three viewport gates.**

Run:
```sh
cd web && npm run check && npx playwright test e2e/accessibility.spec.ts e2e/fixtures.spec.ts
```

- [ ] **Step 3: Complete D2 current-state requirements evidence.**

Run:
```sh
CGO_ENABLED=1 go test -tags sqlite_fts5 ./... -count=1
CGO_ENABLED=1 go vet -tags sqlite_fts5 ./...
CGO_ENABLED=1 go test -race -tags sqlite_fts5 ./internal/application ./internal/workbench ./internal/events ./internal/jobs ./internal/cli ./internal/mcp -count=1
cd web && npm ci && npm audit --audit-level=low && npm run check
cd .. && git diff --exit-code -- web/dist && git diff --check
```

Expected: Phase 3A D2 records every task ID, route, path, test, observed command, three fixture journeys, security review, and requirement review with no blocker.

- [ ] **Step 4: Commit Milestones C/D evidence.**

```sh
git add internal/events internal/jobs internal/workbench web testdata/workbench docs/verification web/dist
git commit -m "test(workbench): complete phase 3a acceptance"
```

## Task 9: Complete Phase 3B0 bounded agent-kernel tracer

**Files:**
- Create exact B0.1–B0.6d files listed in `2026-07-23-hermes-inspired-agent-operations-port.md` rows B0.1 through B0.6d.
- Modify serialized `internal/workbench/api.go`, `internal/cli/open.go`, `internal/workbench/handler.go`, frontend transport/shell, and `web/dist/**` only at their stated handoffs.

**Interfaces:**
- `prowl.operations/v1` owns local principal, immutable profile/session state, operations outbox, authority epoch, retention floor, and watermark.
- B0 exposes only `search_context`, `get_context`, and rooted `read_source` to the scripted fake/OpenAI-compatible session.
- Operations cursor: `{operations,<local-principal>,epoch,sequence}`.

- [ ] **Step 1: Deliver B0.1–B0.5 with their exact isolated RED/GREEN gates.**

Run the five commands in rows B0.1–B0.5 of the Hermes-port plan; each must pass before API composition begins.

- [ ] **Step 2: Compose B0.6a–B0.6d in order.**

Run:
```sh
CGO_ENABLED=1 go test -race -tags sqlite_fts5 ./internal/operations ./internal/events ./internal/session ./internal/workbench -run 'Test(SessionRoutes|OperationsSSE|OutboxTransaction|CommitBeforePublish|ConnectedSubscriberSweep|RestartReplay)' -count=1
cd web && npm test -- --run src/features/session src/transport/events.test.ts src/app/App.test.tsx && npm run build
cd .. && CGO_ENABLED=1 go test -tags sqlite_fts5 ./internal/operations ./internal/profile ./internal/session ./internal/agent ./internal/toolruntime ./internal/skill ./internal/application ./internal/workbench ./internal/cli -count=1
cd web && npm run check && npx playwright test e2e/session-tracer.spec.ts
```

- [ ] **Step 3: Record B0 crash oracle and commit.**

The compiled fixture must start a session, produce cited evidence, be killed after a committed turn, and resume with identical frozen prompt/tool hashes, server-derived actor fields, no secret leakage, and scoped replay/reset behavior.

## Task 10: Complete Phase 3C0 bounded Kanban/live-operations tracer

**Files:**
- Create exact C0.1–C0.5c files listed in Hermes-port rows C0.1 through C0.5c.

**Interfaces:**
- `prowl.board/v1` owns boards, tasks, dependencies, comments, runs, review decisions, outbox, and publisher watermark.
- Board cursor: `{board,board-id,epoch,sequence}`.
- Only the native task worker and task-scoped tools `show`, `comment`, `heartbeat`, `block`, and `complete` reach the board tracer.

- [ ] **Step 1: Deliver C0.1 and C0.2 before any worker/UI.**

Run:
```sh
CGO_ENABLED=1 go test -race -tags sqlite_fts5 ./internal/events ./internal/taskboard -run 'Test(BoardMigrationV1|TaskOutboxTransaction|CommitBeforePublish|CursorReset)' -count=1
CGO_ENABLED=1 go test -race -tags sqlite_fts5 ./internal/taskboard -run 'Test(Lifecycle|ReviewGate|ExpectedVersion|TerminalOutcome)' -count=1
```

- [ ] **Step 2: Deliver C0.3–C0.5c in their listed dependency order.**

Run the exact C0.3–C0.5c commands from the Hermes-port table, ending with:
```sh
cd web && npm run check && npx playwright test e2e/operations-tracer.spec.ts
```

- [ ] **Step 3: Record the C0 kill/restart oracle and commit.**

Prove exactly one claim wins; board-scoped reconnect works; stale workers cannot complete; review leads to `done`; all publishers/dispatchers/workers join at shutdown; no committed event/outcome is lost.

## Task 11: Complete Phase 3B and Phase 3C breadth

**Files:**
- Extend B0 packages only through their stable interfaces: `internal/{operations,profile,session,agent,toolruntime,skill,approval,workbench,mcp,cli}/**`.
- Extend C0 packages only through ordered migrations: `internal/{events,taskboard,runner,dispatcher,automation,workbench,mcp,cli}/**`.
- Create B-CTX1, B-SK1, S6-SK1, S6-SK2, S6-SK3, and S7-SKUI exact files from Hermes-port rows 523–528.

**Interfaces:**
- Child effective capabilities and permissions are subsets after alias expansion; child approval is never weaker.
- State/event appends share transactions; no scalar global cursor is introduced.
- Normal session schemas exclude taskboard tools unless explicitly task scoped.

- [ ] **Step 1: Complete the B-CTX1 and B-SK1 gates before mutable skill work.**

Run:
```sh
CGO_ENABLED=1 go test -tags sqlite_fts5 ./internal/agent ./internal/workbench -run 'Test(ContextPrecedence|NestedRootScope|RoleSafeOverlay|TrustBoundary|ExposureManifest)' -count=1
CGO_ENABLED=1 go test -tags sqlite_fts5 ./internal/skill -run 'Test(QualifiedResolution|LocalPrecedence|Readiness|PlatformAndDisabled|ProfileIsolation|NewSessionReload)' -count=1
```

- [ ] **Step 2: Complete session/provider/approval/delegation breadth, then run the Phase 3B oracle.**

Run:
```sh
CGO_ENABLED=1 go test -race -tags sqlite_fts5 ./internal/operations ./internal/profile ./internal/session ./internal/toolruntime ./internal/skill ./internal/agent ./internal/approval ./internal/workbench ./internal/mcp ./internal/cli -run 'Test(SessionLifecycle|PromptAndSchemaStable|SkillViewDoesNotMutatePrompt|ChildCapabilitySubset|Approval|SecretRedaction)' -count=1
cd web && npx playwright test e2e/session-lifecycle.spec.ts
```

- [ ] **Step 3: Complete durable operations breadth and run the Phase 3C oracle.**

Run:
```sh
CGO_ENABLED=1 go test -race -tags sqlite_fts5 ./internal/events ./internal/taskboard ./internal/runner ./internal/dispatcher ./internal/automation ./internal/workbench ./internal/mcp ./internal/cli -run 'Test(OperationsLifecycle|AdapterParity|ExactlyOneClaim|StaleRunRejected|CommitBeforePublish|RestartReplay|ScopedCursor|ReviewGate)' -count=1
cd web && npx playwright test e2e/operations-lifecycle.spec.ts
```

- [ ] **Step 4: Commit each independently accepted breadth slice.**

Use narrow commits whose message names the completed contract, migration, and adapter surface.

## Task 12: Complete Phase 3C1 pinned Kanban behavior

**Files:**
- Create `internal/taskboard/{specification.go,specification_test.go,decompose.go,decompose_test.go,template.go,template_test.go}`.
- Create `internal/workbench/{board_spec_api.go,board_spec_api_test.go}`.
- Create `internal/runner/{project_workspace.go,project_workspace_test.go}`.
- Create `internal/dispatcher/{promotion.go,promotion_test.go,orchestrator.go,orchestrator_test.go}`.
- Create `internal/taskboard/migrations/004_project_links.sql` and `internal/taskboard/testdata/templates/v1/**`.

- [ ] **Step 1: Complete C1.1 through C1.5 in table order.**

Run the exact five gates in Hermes-port rows 558–562. HP-070 swarm behavior remains absent until a new independently reviewed exact task is approved.

- [ ] **Step 2: Commit pinned behavior evidence.**

```sh
git add internal/taskboard internal/workbench internal/runner internal/dispatcher
git commit -m "feat(taskboard): add pinned workflow behaviors"
```

## Task 13: Complete Phase 4 bridge and Obsidian integration

**Files:**
- Create `internal/bridge/{protocol.go,server.go,server_test.go,compat_test.go}` and `internal/bridge/testdata/v1/**`.
- Create `internal/cli/{bridge.go,bridge_test.go}`.
- Create/modify `integrations/obsidian/{manifest.json,src/main.ts,src/**,tests/**}` after the bridge gate.

**Interfaces:**
- `prowl-agent bridge --stdio` v1 uses bounded NDJSON request/response/event IDs, cancellation, capability negotiation, redaction, and shutdown.
- Obsidian calls the bridge/API only; it never opens SQLite.

- [ ] **Step 1: Write framing, oversize, cancellation, negotiation, and compatibility fixtures first.**

Run:
```sh
CGO_ENABLED=1 go test -race -tags sqlite_fts5 ./internal/bridge ./internal/cli -run 'Test(Framing|Cancellation|Capabilities|CompatibilityV1|Oversize|Shutdown)' -count=1
```

- [ ] **Step 2: Implement vault/project setup, source/evidence navigation, review-safe knowledge edits, and mobile capability gating.**

- [ ] **Step 3: Build, test, and record reproducible Obsidian review artifacts.**

## Task 14: Complete Phase 5 memory, research, and automation

**Files:**
- Create focused packages for observations, memory proposals, retention/redaction, research jobs, and automation triggers under `internal/` with tests and migrations.
- Modify `internal/{session,operations,taskboard,workbench,mcp,cli}/**` only through their stable adapters.

**Interfaces:**
- Every memory/research assertion retains source, policy, retention class, and proposal/review provenance.
- Cron/webhook operations are idempotent task/session ingress, not an alternate lifecycle authority.

- [ ] **Step 1: Add failing tests for opt-in capture, redaction, retention, deletion, and proposal-only promotion.**
- [ ] **Step 2: Implement observation adapters for Claude Code, Codex, OMP, and generic MCP without storing source/reply bodies by default.**
- [ ] **Step 3: Implement resumable cited research workflows and proposal-only gardening.**
- [ ] **Step 4: Run retention/privacy, citation freshness, restart, and automation idempotency gates; record evidence and commit each accepted slice.**

## Task 15: Complete Phase 6 traceability, multilingual maturity, and ecosystem

**Files:**
- Create traceability/adaptor/SDK packages under `internal/` and feature pages under `web/src/features/`.
- Create source-adapter and capability-pack compatibility fixtures under `testdata/`.

**Interfaces:**
- Requirement → decision → code → test → change links remain citation-backed.
- Adapter/plugin contracts negotiate version, permissions, provenance, and explicit workspace scope.

- [ ] **Step 1: Implement Spec Kit traceability with failing citation and drift tests.**
- [ ] **Step 2: Add locale infrastructure, Spanish/Portuguese catalogs, and multilingual retrieval/UI benchmark fixtures.**
- [ ] **Step 3: Add HTML/PDF/GitHub adapters only after redaction/provenance compatibility tests pass.**
- [ ] **Step 4: Add registry, scoped cross-workspace search, plugin catalog, and SDK compatibility tests.**
- [ ] **Step 5: Run third-party adapter permission/provenance acceptance and commit each independently accepted surface.**

## Task 16: Complete Phase 7 management and delivery surfaces

**Files:**
- Create management pages/components under `web/src/features/` and constrained plugin SDK packages.
- Extend stable management services under `internal/` without bypassing auth/application boundaries.

**Interfaces:**
- Remote mode is opt-in and requires TLS/proxy trust, multi-user authorization, CSRF protection, and short-lived stream tickets.
- Local usage analytics has no outbound telemetry.
- TUI, broader ACP, and desktop surfaces use the Phase 4 bridge contract.

- [ ] **Step 1: Add management UI/API/CLI parity for profiles, sessions, models, toolsets, skills, plugins, config, logs, health, repair, usage, and updates.**
- [ ] **Step 2: Add remote-mode security tests before enabling any non-loopback listener.**
- [ ] **Step 3: Add plugin page/slot SDK, representative third-party plugin, import/export/migration, and messaging/pairing acceptance.**
- [ ] **Step 4: Audit every selected Hermes parity ledger item as implemented, adapted, explicitly deferred, or rejected with executable evidence.**

## Task 17: Run read-only real-project corpus and final cross-phase acceptance

**Files:**
- Modify: `scripts/read-only-corpus-smoke.sh`, `docs/verification/full-roadmap-ledger.md`, phase verification documents.
- Create: corpus reports under `docs/verification/` with no source excerpts or secrets.

- [ ] **Step 1: Run isolated overlay tests for each corpus target.**

Run the harness against:
```sh
scripts/read-only-corpus-smoke.sh /home/nero/Work/livewall-poc
scripts/read-only-corpus-smoke.sh /home/nero/Work/glazepkg
scripts/read-only-corpus-smoke.sh /home/nero/Work/ryomotion
scripts/read-only-corpus-smoke.sh /home/nero/Work/ryoku-arch
```

Expected: no writes occur beneath `/home/nero/Work`; reports identify language/candidate behavior and source-symlink outcomes.

- [ ] **Step 2: Run final source, race, vet, frontend, browser, security, migration, performance, plugin, and requirement audits.**

Run:
```sh
CGO_ENABLED=1 go test -tags sqlite_fts5 ./... -count=1
CGO_ENABLED=1 go test -race -tags sqlite_fts5 ./... -count=1
CGO_ENABLED=1 go vet -tags sqlite_fts5 ./...
go mod verify
go mod tidy -diff
cd web && npm ci && npm audit --audit-level=low && npm run check
cd .. && git diff --exit-code -- web/dist && git diff --check
```

- [ ] **Step 3: Record every phase's current evidence and independent review disposition.**

No phase is marked complete from test count, route count, a mock, or a previously written handoff alone.

## Task 18: Replace the installed binary only after acceptance

**Files:**
- Replace atomically: `/home/nero/.local/bin/prowl-agent`.
- Modify: `docs/verification/full-roadmap-ledger.md` with installed build identity and smoke evidence.

**Interfaces:**
- Consumes: accepted release candidate produced outside `~/.local/bin/prowl-agent`.
- Produces: the verified current executable selected by `PATH`.

- [ ] **Step 1: Build an installation candidate outside the target.**

Run:
```sh
CGO_ENABLED=1 go build -tags sqlite_fts5 -o /home/nero/.cache/prowl-agent-candidate ./cmd/prowl-agent
```

- [ ] **Step 2: Run candidate smoke paths before replacement.**

Run candidate version, `status`, query against an isolated fixture, and `open --no-browser` against the compiled-binary browser fixture. Confirm redacted ordinary output and protected one-time handoff behavior.

- [ ] **Step 3: Atomically replace the old executable.**

Run:
```sh
install -m 0755 /home/nero/.cache/prowl-agent-candidate /home/nero/.local/bin/.prowl-agent.new
mv -f /home/nero/.local/bin/.prowl-agent.new /home/nero/.local/bin/prowl-agent
```

Expected: the old `5e103fc` executable is replaced without an interval where no executable exists.

- [ ] **Step 4: Verify the installed binary and record release evidence.**

Run:
```sh
type -a prowl-agent
prowl-agent version
prowl-agent --help
```

Expected: PATH resolves the new build, CLI output is healthy, and the ledger records the exact candidate/build identity.

## Plan self-review

- Full scope coverage: Tasks 1–3 cover Phase 0–2 evidence; Tasks 4–8 cover Phase 3A; Tasks 9–12 cover Phase 3B0/3C0/3B/3C/3C1; Tasks 13–16 cover Phases 4–7; Tasks 17–18 cover corpus, final acceptance, and binary replacement.
- Security coverage: bootstrap bearer separation, output redaction, exact origin/host boundaries, scoped cursors, secret redaction, and remote-mode opt-in are explicit.
- Data integrity coverage: canonical knowledge, bounded rooted reads, migrations/backups, transactional outboxes, restart recovery, and overlay-only corpus state are explicit.
- No implementation task bypasses a prior dependency or shared-seam owner.
