# Hyakki engine audit (read-only)

> Sanitation note (2026-12-10): this audit predates removal of the model gateway. The retained `snapshots/hyakki-app-engine/` holds only the fork's 367 added or modified paths, without its gateway test change; the integration snapshot was cut to its 22 code-intelligence files. See `../README.md`.

Generated 2026-12-10. No builds, no tests, no `prowl init`, no source edits. Files compared byte-for-byte with `filecmp`; git histories queried read-only.

## 1. Locations compared

- A = `/home/nero/Work/hyakki-app/packages/prowl-engine` (Go, module `github.com/neur0map/prowl`, 1067 files)
- B = `/home/nero/Work/prowl-engine` (baseline HEAD `5ba05eb922ff023e3cbc2b9a3768829179bca980`, v0.17.2; 790 files excluding `.git` and untracked `consolidation/`)
- C = `/home/nero/Work/hyakki-app/apps/server/src/prowl` (TypeScript server integration, 19 entries incl. `legacy-migrations/` with 3 files; no counterpart in B)

## 2. Headline findings

1. **A is a strict superset of B**: 790 common paths, 0 files only in B, 91 common files modified in A, **277 files only in A** (+ 28 under `third_party/`). Totals: 277 A-only files = 582,289 lines (≈18 MB of `third_party` dominates, 28 files); 91 modified files = +7,967/-798 lines vs B.
2. **A was imported from exactly baseline `5ba05eb922ff023e3cbc2b9a3768829179bca980`** (stated in `packages/prowl-engine/NOTICE.md` and `.vite-hooks/prowl-upstream-blobs.json` → `"commit"`). CHANGELOG.md, `cmd/prowl/*`, `pkg/`, `skills/`, `docs/`, `scripts/`, `testdata/` etc. are byte-identical to B. `cmd/prowl/main.go` still stamps `v0.17.2`.
3. **Installed revision `173fc779b17008a1a0d495313eaf2ba31c185103` (installed `/home/nero/.local/bin/prowl` reports `prowl v0.17.3`) is NOT in hyakki-app history** (`git cat-file -t` fails; `git log --all -S<hash>` fails because the repo is a partial clone whose promisor remote `https://github.com/Ryoku-dev/hyakki.git` returns "Repository not found"). Neither is `5ba05eb` present as an object in hyakki-app; only its text name appears in NOTICE.md and the blob manifest. The hash is also absent from B (`/home/nero/Work/prowl-engine`) objects. Nothing in A advertises v0.17.3 (no version bump; CHANGELOG identical to B). So v0.17.3 changes (if any) exist only in the installed binary/upstream, not here.
4. **Hyakki additions are NOT a separate git lineage on the engine.** All of A's divergence from B (all 277 added files and the 91 modifications) is already inside the single squash commit `09011e5fcb` "feat: import Prowl engine" (2026-11-29, author `sim`), except the 6 small follow-ups in section 5. The per-feature history therefore cannot be recovered from git; only the file inventory below attributes it.
5. **Languages**: language set (tree-sitter grammars in go.mod, `internal/parse/detect.go` case list) is the same set in A and B (lua, python, javascript, typescript, tsx, markdown, bash, css, scss, json, yaml, toml, ini, qml, cpp/c, fish, go, rust, java, ruby, csharp, php, kotlin, dart, elixir, swift, plist, pbxproj, xcconfig, hyprlang, rasi, generic). **No new languages were added**; A deepens resolution for them. TypeScript additions are in A only (see §4.1).
6. **Uncommitted work**: `git status` in hyakki-app = only untracked `docs/superpowers/` (plans/specs for omp & local models, unrelated to the engine). No uncommitted engine/server-prowl changes. Worktrees: `hyakki/upgrade-advanced-workflow-gui` (clean, same commit as main), `upstream-fixes` (clean). `.../demo-launch-8dd545fe` directory exists under `~/.hyakki/worktrees/hyakki-app/` but is not a registered worktree (only an untracked README.md). One stash (`lint-staged automatic backup`, 2026-11-29 15:25) predates the import: its tree lacks the later Python/Go/Ruby/Java commits, nothing unique for the engine.
7. **Branches**: no branch holds engine content absent from main. `origin/upstream-fixes`/`upstream-fixes` (ahead of main by upstream-sync commits) change only `apps/server/src/prowl/ProwlWorker.test.ts` (+17/-9, a test race fix; commits `160621a203`/`db79515aa2`, `6cb0c7d4e5`/`7130e52d68` style). No language branch exists.
8. **Checkpoint refs** (`refs/hyakki/orchestration-v2/checkpoints/*`, `refs/t3/...`): 24 distinct `packages/prowl-engine` trees exist across 198+ refs. All differ from main only by being older/partial states of the import (mostly fewer files). Only two files exist in a checkpoint and nowhere else: `internal/embed/windows_test.go` and `internal/store/vector_windows_test.go` (tree `7d9c46276aa2…`, ref `refs/t3/orchestration-v2/checkpoints/M2RjMjViM2IxNTI3M2ZhMDQ3OTk0MmVkN2ViYjcwODk/ordinal/13`, commit `b5aecd08ef`); they were dropped before the final import. Recoverable via `git show b5aecd08ef:packages/prowl-engine/internal/embed/windows_test.go`.

## 3. Commits touching the two paths (hyakki-app, `git log --all` scoped, deduped)

| commit | date | scope | summary |
|---|---|---|---|
| `09011e5fcb` | 2026-11-29 | engine | feat: import Prowl engine (entire diff vs baseline, incl. .vite-hooks policy + blob manifest) |
| `d6ce95b47c` | 2026-11-29 | engine | fix(engine): index Java records and sandbox knowledge lint (java.go, knowledge/lint.go, cmd/hyakki-engine/ephemeral.go) |
| `762e85de4f` | 2026-11-29 | engine | fix(prowl): attribute Ruby singleton methods to their class (extract/ruby.go) |
| `a52854980b` | 2026-11-29 | server | feat(server): integrate native Prowl code intelligence (apps/server/src/prowl/* + cli/code.ts, sandbox adapters, contracts, migrations 121/123/124) |
| `9e89def0b4` | 2026-11-29 | engine | fix(prowl): index embedded Go fields (extract/go.go) |
| `886a336fac` | 2026-11-29 | engine | fix(prowl): index Python assignment expressions (extract/python.go) |
| `27d8c51c79` | 2026-11-29 | engine | test(prowl): verify Python assignment indexing |
| `16bc666d63` | 2026-11-30 | engine | dashboard/Yokai commit: cmd/hyakki-engine/main.go (+34), vector_drain_test.go, application/managed_project.go(+test), application/project.go |
| `160621a203/db79515aa2, 6cb0c7d4e5/7130e52d68` | later | server | ProwlWorker.test.ts race fix (only on upstream-fixes branches, not on main) |

Related outside-scope Prowl commits on main (integration): `38d9515e1e` package Prowl engine (release), `e7ab49758d` Codex Prowl instructions, `df62788310` isolate Prowl session env, `e8d1e9a9ef` usage savings UI, `fdc9841f2f` enable native Prowl across harnesses, `f93aa5efca` clarify partial savings, `659f63ad06` release fix (SQLite Go module download), `e76d12580e` Yokai/workflow canvas (touches mcp/toolkits/prowl).

## 4. Feature map (A over B)

### 4.1 Language/indexing features (all new in A)

- **TypeScript/JavaScript**: enum members as `enum_member` symbols (`extract/typescript.go`, `typescript_enum_test.go`); `.mts/.cts` impact + alias/workspace-package resolution and preference rules (`index/ts_module_extensions_test.go`); export-from / `require()` / dynamic `import()` string captures; destructured top-level variables; ambient + `namespace` (`internal_module`) variables/modules; method/property signatures and private fields; `jsStringLiteral` parsing (`extract/js_string.go`); scope tracking (`extract/javascript_scope.go`, `variable_scope.go`, `value_pattern.go`); call resolution through import aliases and re-exports (`query/js_import_alias.go`, `query/js_reexport.go`); `index/reexport_test.go`, `js_dynamic_import_test.go`; `extract/module_values_test.go`, `require_shadow_test.go`.
- **Go**: module/workspace-aware resolution (`internal/gomod/*`: modules, go.work uses, replacements, requires, build files), build-constraint evaluation with gini SAT (`index/go_build_context.go`, `third_party/gini`), receiver contexts (`index/go_receiver_context.go`, `store/go_receivers.go`), embedded-field indexing (commit `9e89def0b4`), package-qualified import calls (`query/go_import_calls.go`), schema tables `go_file_packages`, `go_conditional_files`, `go_file_constraints`, `go_method_receivers`.
- **Rust**: cargo targets/features/cfg/edition awareness, direct+external re-exports, library visibility, import calls, binary-crate graph (`query/rust_*.go`: dependencies, cfg, direct_cfg, edition, external_reexports, external_use, import_calls, library_visibility, reexports, binary_graph) + `cmd/hyakki-engine/rust_*_test.go`.
- **C/C++**: `compile_commands.json` reader (`internal/cppcommands`), include-search/response-file keying (`internal/cppcontext`), conditional (#if) evaluation + caches (`cppcommands/condition*.go`), forced includes, macro/typedef scope (`graph/cpp_*.go`, `index/cpp_*.go`, `extract/cpp.go` +466); extensions `.h++ .ipp .tpp .inl` added in `parse/detect.go`.
- **Python**: `.pyi/.pyw`, named expressions (`:=`, commit `886a336fac`), from/aliased imports, owner positions, import-call resolution (`query/python_import_calls.go`).
- **Java** records/constructor/initializer scope; **Ruby** singleton methods + `require`; **Kotlin** (+149 extract), **PHP** (+64/-23, dependency), **C#** owners (+test), **Dart** calls (`query/dart_calls.go`), **Elixir** calls (`query/elixir_calls.go`), **Swift** local Windows-portable parser fork (`third_party/swift`, go.mod `replace`).
- Shebang detection rewritten (env -S/-u, node/ruby/php/python3.x) and `.pyi .pyw` in `parse/detect.go`.

### 4.2 Engine/command surface

- New cmd `cmd/hyakki-engine` (54 files): JSON worker invoked by the server; operations `find, definition, references, outline, callers, callees, impact, changed, wip, doctor, entrypoints, tests, knowledge-list/show/lint/proposals/proposal-show/propose/decide, search, context, review-plan, review-unit, review-check, overview, status`; ephemeral sandbox mode (`ephemeral*.go`, linux review state/cleanup/signal helpers). Review next-commands are rewritten from `prowl review …` to `hyakki code review-unit|review-check`.
- B's `cmd/prowl` (full CLI incl. setup, review-eval etc.) is unchanged in A.
- New internal packages in A: `cppcommands`, `cppcontext`, `gomod`, `rootcwd`, `sourcefilter`, `embed/unicode9`; new files in `application/managed_project.go` (host-state-dir managed project open/refresh), `boundedio/reparse_decode.go`, `review/persist_{lock,root,rename_*}.go`, `review/git_root_linux.go`, `knowledge/pinned_lock*.go`, `store/indexed_source.go`, `store/go_modules.go`, `query/call_syntax*.go`.
- Hardening: pinned/locked knowledge repository, FIFO/secure-file checks, root-identity binding for review/capture/query (`WithRootIdentity`), gitwildmatch ignore handling (`walk_gitignore_test.go`, `walk_gitwildmatch_test.go`), symlink-root tests.
- Embedding: Unicode-9 normalizer + BERT category tables, wordpiece/segments changes, lazy vector drain, `idx_chunks_file_line`.

### 4.3 Server integration (C) and outside-package glue

`apps/server/src/prowl/`: ProwlBinary (resolves `hyakki-prowl-engine[.exe]` from config/`HYAKKI_DEV_PROWL_ENGINE_PATH`/bundle), ProwlEngine (JSON protocol, measurement `answer_bytes/baseline_bytes`), ProwlWorker, ProwlService, ProwlWorkspace, ProwlEnvironment, ProwlRunCapabilities, ProwlSavings, http.ts (environment HTTP), legacy-migrations 121/123/124, plus tests. Files outside the two paths that the feature needs (112 files mentioning prowl; main groups):

  - `.github/workflows/linux-release.yml`
  - `.repos/effect/pnpm-lock.yaml`
  - `.vite-hooks/policy.mjs`
  - `.vite-hooks/policy.test.mjs`
  - `README.md`
  - `apps/desktop/src/backend/DesktopBackendConfiguration.test.ts`
  - `apps/desktop/src/backend/DesktopBackendConfiguration.ts`
  - `apps/desktop/src/wsl/DesktopWslDevProwl.test.ts`
  - `apps/desktop/src/wsl/DesktopWslEnvironment.test.ts`
  - `apps/desktop/src/wsl/DesktopWslEnvironment.ts`
  - `apps/mobile/src/features/usage/UsageRouteScreen.tsx`
  - `apps/mobile/src/i18n/translations/de.json`
  - `apps/mobile/src/i18n/translations/en.json`
  - `apps/mobile/src/i18n/translations/es.json`
  - `apps/mobile/src/i18n/translations/fr.json`
  - `apps/mobile/src/i18n/translations/ja.json`
  - `apps/mobile/src/i18n/translations/ko.json`
  - `apps/mobile/src/i18n/translations/pt-BR.json`
  - `apps/mobile/src/i18n/translations/ru.json`
  - `apps/mobile/src/i18n/translations/sv.json`
  - `apps/mobile/src/i18n/translations/zh.json`
  - `apps/mobile/src/state/usageProwl.test.ts`
  - `apps/server/scripts/acp-mock-agent.ts`
  - `apps/server/src/cli/code.ts`
  - `apps/server/src/cli/codeGuides.test.ts`
  - `apps/server/src/cli/config.ts`
  - `apps/server/src/cli/knowledgeGuide.ts`
  - `apps/server/src/cli/sandboxCode.test.ts`
  - `apps/server/src/cli/sandboxCode.ts`
  - `apps/server/src/config.ts`
  - `apps/server/src/mcp/toolkits/prowl/handlers.ts`
  - `apps/server/src/mcp/toolkits/prowl/prowl.test.ts`
  - `apps/server/src/mcp/toolkits/prowl/tools.ts`
  - `apps/server/src/orchestration-v2/Adapters/AcpRegistryAdapterV2.test.ts`
  - `apps/server/src/orchestration-v2/Adapters/ClaudeAdapterV2.test.ts`
  - `apps/server/src/orchestration-v2/Adapters/ClaudeAdapterV2.ts`
  - `apps/server/src/orchestration-v2/Adapters/CodexAdapterV2.test.ts`
  - `apps/server/src/orchestration-v2/Adapters/CodexAdapterV2.ts`
  - `apps/server/src/orchestration-v2/Adapters/CodexProwlSandbox.test.ts`
  - `apps/server/src/orchestration-v2/Adapters/ProwlSandboxWorkspace.test.ts`
  - `apps/server/src/orchestration-v2/Adapters/ProwlSandboxWorkspace.ts`
  - `apps/server/src/orchestration-v2/Adapters/ProwlWorkspaceGuard.test.ts`
  - `apps/server/src/orchestration-v2/Adapters/ProwlWorkspaceGuard.ts`
  - `apps/server/src/persistence/Migrations.test.ts`
  - `apps/server/src/persistence/Migrations.ts`
  - `apps/server/src/provider/CodexProvider.test.ts`
  - `apps/server/src/provider/CodexProvider.ts`
  - `apps/server/src/provider/Drivers/ClaudeDriver.ts`
  - `apps/server/src/provider/Drivers/CodexDriver.ts`
  - `apps/server/src/provider/Drivers/CodexManagedProvider.ts`
  - `apps/server/src/provider/ProviderHostLive.ts`
  - `apps/server/src/provider/acp/AcpJsonRpcConnection.test.ts`
  - `apps/server/src/server.ts`
  - `apps/server/src/usage/UsageService.test.ts`
  - `apps/server/src/usage/UsageService.ts`
  - `apps/server/src/usage/prowlSavings.test.ts`
  - `apps/server/src/usage/prowlSavings.ts`
  - `apps/web/src/components/CommandPalette.tsx`
  - `apps/web/src/components/dashboard/DashboardPage.tsx`
  - `apps/web/src/components/dashboard/dashboard.logic.ts`
  - `apps/web/src/components/usage/UsagePage.tsx`
  - `apps/web/src/components/usage/UsageProviderChart.browser.test.tsx`
  - `apps/web/src/components/usage/UsageProviderChart.tsx`
  - `apps/web/src/i18n/translations/de.json`
  - `apps/web/src/i18n/translations/en.json`
  - `apps/web/src/i18n/translations/es.json`
  - `apps/web/src/i18n/translations/fr.json`
  - `apps/web/src/i18n/translations/ja.json`
  - `apps/web/src/i18n/translations/ko.json`
  - `apps/web/src/i18n/translations/pt-BR.json`
  - `apps/web/src/i18n/translations/ru.json`
  - `apps/web/src/i18n/translations/sv.json`
  - `apps/web/src/i18n/translations/zh.json`
  - `apps/web/src/state/usage.ts`
  - `apps/web/src/state/usageProwl.test.ts`
  - `docs/operations/00_development.md`
  - `docs/operations/03_release.md`
  - `docs/user/cli.md`
  - `docs/user/thread-sidebar.md`
  - `docs/user/usage.md`
  - `evals/mcp-tool-use/cases/code-intelligence.ndjson`
  - `packages/contracts/src/desktopBootstrap.ts`
  - `packages/contracts/src/environmentHttp.ts`
  - `packages/contracts/src/usage.ts`
  - `packages/effect-codex-app-server/src/replay.ts`
  - `packages/provider-acp/src/server/AcpSessionRuntime.ts`
  - `packages/provider-acp/src/server/clientTerminals.test.ts`
  - `packages/provider-acp/src/server/clientTerminals.ts`
  - `packages/provider-acp/src/server/sessionEnvironment.test.ts`
  - `packages/provider-core/src/server/ProviderHost.ts`
  - `packages/provider-core/src/server/instanceEnvironment.test.ts`
  - `packages/provider-core/src/server/instanceEnvironment.ts`
  - `packages/provider-cursor/src/server/CursorAgentSdkProcessRunner.test.ts`
  - `packages/provider-cursor/src/server/CursorAgentSdkProcessRunner.ts`
  - `packages/provider-muse/src/server/adapter.test.ts`
  - `packages/provider-muse/src/server/adapter.ts`
  - `packages/provider-pi/src/server/adapter.test.ts`
  - `packages/provider-pi/src/server/adapter.ts`
  - `packages/provider-pi/src/server/mcpExtensionSource.test.ts`
  - `packages/provider-pi/src/server/mcpExtensionSource.ts`
  - `packages/provider-pi/src/server/mcpInjection.test.ts`
  - `packages/provider-pi/src/server/mcpInjection.ts`
  - `packages/shared/src/usageMerge.test.ts`
  - `packages/shared/src/usageMerge.ts`
  - `scripts/build-cli-archive.test.ts`
  - `scripts/build-cli-archive.ts`
  - `scripts/build-desktop-artifact.test.ts`
  - `scripts/build-desktop-artifact.ts`
  - `scripts/dev-prowl-build.test.ts`
  - `scripts/dev-runner.test.ts`
  - `scripts/dev-runner.ts`
  - `vite.config.ts`

Build/packaging: `scripts/build-desktop-artifact.ts` (stages `packages/prowl-engine`, builds `./cmd/hyakki-engine` → `prowl-engine/hyakki-prowl-engine`), `scripts/build-cli-archive.ts`, `scripts/dev-runner.ts` (`installBuiltProwl`), `.github/workflows/linux-release.yml`, `vite.config.ts`. Upstream guard: `.vite-hooks/policy.mjs` + `.vite-hooks/prowl-upstream-blobs.json` (727 inherited-blob hashes; repository `https://github.com/neur0map/prowl`, commit `5ba05eb…`, additionalSources `golang.org/x/text@v0.21.0/unicode/norm`, `go-sitter-forest/swift@v1.9.5`). MCP tool `hyakki_code_search` at `apps/server/src/mcp/toolkits/prowl/tools.ts` (also `handlers.ts`); CLI `apps/server/src/cli/code.ts` (`hyakki code …` incl. `review-guide`, `review-plan`, `review-unit`, `review-check`, `review-cleanup`); contract `CodeOperation` in `packages/contracts/src/environmentHttp.ts:773` (folders, search, find, definition, references, outline, callers, callees, impact, changed, wip, doctor, entrypoints, tests, knowledge-*, context, review-plan, review-unit, overview, status).

## 5. Classification summary

| class | A-only files | modified files |
|---|---|---|
| Hyakki sandbox/ephemeral engine worker & path-safety | 34 | 1 |
| C/C++ (compile_commands, include/macro/conditional context) | 28 | 1 |
| Embeddings / vector store / semantic segments | 5 | 8 |
| Go (modules/workspaces/build constraints/receivers/embedded fields) | 30 | 2 |
| TypeScript/JavaScript (enum members, .mts/.cts, re-exports, dynamic import, aliases, scopes) | 21 | 3 |
| PHP | 1 | 2 |
| Python (.pyi/.pyw, named expressions, imports, owners) | 10 | 2 |
| Ruby (singleton methods, require, owners) | 2 | 2 |
| Rust (cargo targets/features/cfg/editions/reexports/binary graph) | 38 | 2 |
| Cross-language variable/value extraction | 4 | 0 |
| Index/parse/graph/context core | 10 | 19 |
| Embedding tokenizer Unicode tables/normalizer | 13 | 0 |
| Knowledge store hardening (pinned lock, FIFO/secure file, proposals) | 15 | 10 |
| C# | 1 | 2 |
| Java (records, constructors, owners) | 5 | 2 |
| Query core (find/def/refs/peek/span/call evidence/pagination) | 15 | 5 |
| Dart | 2 | 2 |
| Elixir | 2 | 0 |
| Review (root identity, locking, atomic persist, snapshot) | 11 | 9 |
| Store/schema/stats | 5 | 10 |
| Go build-constraint SAT solver (vendored gini) | 1 | 0 |
| Swift parser (Windows-portable fork, go.mod replace) | 24 | 0 |
| Other | 0 | 5 |
| Kotlin | 0 | 2 |
| Swift | 0 | 2 |

## 6. Full inventory (paths relative to `packages/prowl-engine`; A = only in hyakki, M = modified vs baseline with +added/-removed lines hyakki-over-baseline)

### Hyakki sandbox/ephemeral engine worker & path-safety (35)

- A `cmd/hyakki-engine/alias_cursor_test.go` (208 lines)
- A `cmd/hyakki-engine/ephemeral.go` (430 lines)
- A `cmd/hyakki-engine/ephemeral_boundary_test.go` (91 lines)
- A `cmd/hyakki-engine/ephemeral_context_knowledge_test.go` (51 lines)
- A `cmd/hyakki-engine/ephemeral_git_linux_test.go` (68 lines)
- A `cmd/hyakki-engine/ephemeral_inbox_missing_bundle_test.go` (27 lines)
- A `cmd/hyakki-engine/ephemeral_knowledge_evidence_test.go` (43 lines)
- A `cmd/hyakki-engine/ephemeral_knowledge_selector_test.go` (32 lines)
- A `cmd/hyakki-engine/ephemeral_review_cleanup_linux.go` (63 lines)
- A `cmd/hyakki-engine/ephemeral_review_cleanup_linux_test.go` (64 lines)
- A `cmd/hyakki-engine/ephemeral_review_read.go` (45 lines)
- A `cmd/hyakki-engine/ephemeral_review_state_linux.go` (68 lines)
- A `cmd/hyakki-engine/ephemeral_review_state_linux_test.go` (246 lines)
- A `cmd/hyakki-engine/ephemeral_review_state_other.go` (16 lines)
- A `cmd/hyakki-engine/ephemeral_signal_linux_test.go` (84 lines)
- A `cmd/hyakki-engine/ephemeral_test.go` (210 lines)
- A `cmd/hyakki-engine/ephemeral_write_test.go` (79 lines)
- A `cmd/hyakki-engine/main.go` (896 lines)
- A `cmd/hyakki-engine/main_test.go` (1445 lines)
- A `cmd/hyakki-engine/overlap_cursor_test.go` (136 lines)
- A `cmd/hyakki-engine/permission_coverage_test.go` (151 lines)
- A `cmd/hyakki-engine/project_knowledge_inbox_test.go` (107 lines)
- A `cmd/hyakki-engine/savings_integration_test.go` (72 lines)
- A `cmd/hyakki-engine/semantic_refresh_test.go` (149 lines)
- A `cmd/hyakki-engine/variable_owners_test.go` (64 lines)
- M `internal/boundedio/open_windows.go` (+0/-50)
- A `internal/boundedio/reparse_decode.go` (57 lines)
- A `internal/boundedio/reparse_decode_test.go` (40 lines)
- A `internal/rootcwd/cwd_linux.go` (69 lines)
- A `internal/rootcwd/cwd_linux_test.go` (334 lines)
- A `internal/rootcwd/cwd_other.go` (17 lines)
- A `internal/rootcwd/environment.go` (25 lines)
- A `internal/sourcefilter/filter.go` (53 lines)
- A `internal/sourcefilter/filter_test.go` (33 lines)
- A `internal/store/ephemeral_test.go` (69 lines)

### C/C++ (compile_commands, include/macro/conditional context) (29)

- A `cmd/hyakki-engine/c_typedef_test.go` (38 lines)
- A `cmd/hyakki-engine/cpp_macro_find_test.go` (70 lines)
- A `internal/cppcommands/clean_system_test.go` (91 lines)
- A `internal/cppcommands/commands.go` (789 lines)
- A `internal/cppcommands/commands_test.go` (164 lines)
- A `internal/cppcommands/condition.go` (229 lines)
- A `internal/cppcommands/condition_cache.go` (74 lines)
- A `internal/cppcommands/condition_cache_test.go` (56 lines)
- A `internal/cppcommands/condition_test.go` (67 lines)
- A `internal/cppcommands/response_boundary_test.go` (112 lines)
- A `internal/cppcontext/search.go` (13 lines)
- A `internal/graph/cpp_condition_source_test.go` (82 lines)
- A `internal/graph/cpp_context.go` (103 lines)
- A `internal/graph/cpp_forced.go` (63 lines)
- A `internal/graph/cpp_root_test.go` (49 lines)
- A `internal/index/cpp_compile_commands_test.go` (646 lines)
- A `internal/index/cpp_conditional_context_test.go` (79 lines)
- A `internal/index/cpp_context_probes.go` (162 lines)
- A `internal/index/cpp_context_probes_test.go` (60 lines)
- A `internal/index/cpp_forced_test.go` (183 lines)
- A `internal/index/cpp_header_context_test.go` (203 lines)
- A `internal/index/cpp_include_cache.go` (104 lines)
- A `internal/index/cpp_include_cache_test.go` (102 lines)
- A `internal/index/cpp_macro_include_test.go` (161 lines)
- A `internal/index/cpp_probe_root_test.go` (48 lines)
- A `internal/parse/extract/cpp_conditions_arithmetic_test.go` (42 lines)
- M `internal/parse/extract/cpp_fish_test.go` (+41/-0)
- A `internal/parse/extract/cpp_macro_test.go` (370 lines)
- A `internal/parse/extract/cpp_typedef_scope_test.go` (17 lines)

### Embeddings / vector store / semantic segments (13)

- A `cmd/hyakki-engine/ephemeral_lazy_vectors_test.go` (48 lines)
- A `cmd/hyakki-engine/vector_drain_test.go` (37 lines)
- M `internal/embed/embed.go` (+165/-35)
- M `internal/embed/embed_test.go` (+36/-0)
- A `internal/embed/segments_test.go` (40 lines)
- M `internal/embed/wordpiece.go` (+141/-19)
- M `internal/embed/wordpiece_test.go` (+121/-2)
- M `internal/index/embed.go` (+96/-19)
- M `internal/index/embed_test.go` (+110/-0)
- A `internal/index/semantic_segments_test.go` (73 lines)
- A `internal/store/vector_segments_test.go` (220 lines)
- M `internal/store/vectors.go` (+208/-17)
- M `internal/store/vectors_test.go` (+1/-0)

### Go (modules/workspaces/build constraints/receivers/embedded fields) (32)

- A `cmd/hyakki-engine/go_alias_test.go` (32 lines)
- A `cmd/hyakki-engine/go_package_values_test.go` (47 lines)
- A `internal/gomod/build_file.go` (14 lines)
- A `internal/gomod/modules.go` (189 lines)
- A `internal/gomod/modules_test.go` (89 lines)
- A `internal/gomod/replacements.go` (188 lines)
- A `internal/gomod/replacements_test.go` (57 lines)
- A `internal/gomod/requires.go` (78 lines)
- A `internal/gomod/requires_test.go` (20 lines)
- A `internal/gomod/workspace.go` (38 lines)
- A `internal/gomod/workspace_resolve.go` (228 lines)
- A `internal/gomod/workspace_resolve_test.go` (244 lines)
- A `internal/gomod/workspace_test.go` (15 lines)
- M `internal/graph/resolve_go_test.go` (+37/-0)
- A `internal/index/go_build_context.go` (234 lines)
- A `internal/index/go_build_context_test.go` (555 lines)
- A `internal/index/go_embedded_fields_test.go` (37 lines)
- A `internal/index/go_plus_module_test.go` (40 lines)
- A `internal/index/go_raw_import_test.go` (36 lines)
- A `internal/index/go_receiver_context.go` (134 lines)
- A `internal/index/go_receiver_context_test.go` (90 lines)
- A `internal/index/go_receiver_lifecycle_test.go` (271 lines)
- A `internal/index/go_receiver_migration_test.go` (64 lines)
- A `internal/parse/extract/go_embedded_fields_test.go` (43 lines)
- M `internal/parse/extract/go_test.go` (+29/-0)
- A `internal/query/go_field_test.go` (30 lines)
- A `internal/query/go_import_calls.go` (144 lines)
- A `internal/query/go_import_calls_test.go` (94 lines)
- A `internal/query/go_interface_method_test.go` (31 lines)
- A `internal/store/go_modules.go` (33 lines)
- A `internal/store/go_receivers.go` (236 lines)
- A `internal/store/go_receivers_test.go` (140 lines)

### TypeScript/JavaScript (enum members, .mts/.cts, re-exports, dynamic import, aliases, scopes) (24)

- A `cmd/hyakki-engine/javascript_owners_test.go` (171 lines)
- A `cmd/hyakki-engine/module_values_test.go` (85 lines)
- A `cmd/hyakki-engine/require_shadow_test.go` (33 lines)
- A `internal/index/js_dynamic_import_test.go` (40 lines)
- A `internal/index/reexport_test.go` (41 lines)
- A `internal/index/ts_module_extensions_test.go` (178 lines)
- A `internal/parse/extract/enum_members_test.go` (25 lines)
- M `internal/parse/extract/javascript.go` (+41/-12)
- A `internal/parse/extract/javascript_fields_test.go` (22 lines)
- A `internal/parse/extract/javascript_scope.go` (207 lines)
- A `internal/parse/extract/js_dynamic_import_test.go` (20 lines)
- A `internal/parse/extract/js_string.go` (124 lines)
- A `internal/parse/extract/js_string_test.go` (39 lines)
- A `internal/parse/extract/module_values_test.go` (86 lines)
- A `internal/parse/extract/offset_representation_test.go` (19 lines)
- A `internal/parse/extract/private_fields_test.go` (22 lines)
- A `internal/parse/extract/reexport_test.go` (25 lines)
- A `internal/parse/extract/require_shadow_test.go` (82 lines)
- M `internal/parse/extract/typescript.go` (+137/-15)
- A `internal/parse/extract/typescript_enum_test.go` (22 lines)
- M `internal/parse/extract/typescript_test.go` (+61/-0)
- A `internal/query/js_import_alias.go` (244 lines)
- A `internal/query/js_import_alias_test.go` (202 lines)
- A `internal/query/js_reexport.go` (136 lines)

### PHP (3)

- A `cmd/hyakki-engine/php_dependency_test.go` (37 lines)
- M `internal/parse/extract/php.go` (+64/-23)
- M `internal/parse/extract/php_test.go` (+14/-2)

### Python (.pyi/.pyw, named expressions, imports, owners) (12)

- A `cmd/hyakki-engine/python_dependency_extensions_test.go` (33 lines)
- A `cmd/hyakki-engine/python_owners_test.go` (71 lines)
- M `internal/graph/resolve_python_test.go` (+43/-0)
- A `internal/index/python_aliased_import_test.go` (41 lines)
- A `internal/index/python_from_import_test.go` (71 lines)
- A `internal/index/python_named_expression_test.go` (60 lines)
- M `internal/parse/extract/python.go` (+111/-3)
- A `internal/parse/extract/python_import_test.go` (36 lines)
- A `internal/parse/extract/python_named_expression_test.go` (40 lines)
- A `internal/parse/extract/python_owners_test.go` (27 lines)
- A `internal/query/python_import_calls.go` (286 lines)
- A `internal/query/python_import_calls_test.go` (65 lines)

### Ruby (singleton methods, require, owners) (4)

- A `cmd/hyakki-engine/ruby_owners_test.go` (82 lines)
- A `internal/index/ruby_require_test.go` (47 lines)
- M `internal/parse/extract/ruby.go` (+121/-7)
- M `internal/parse/extract/ruby_test.go` (+95/-2)

### Rust (cargo targets/features/cfg/editions/reexports/binary graph) (40)

- A `cmd/hyakki-engine/rust_alias_test.go` (505 lines)
- A `cmd/hyakki-engine/rust_cross_reexport_test.go` (67 lines)
- A `cmd/hyakki-engine/rust_custom_dependency_test.go` (56 lines)
- A `cmd/hyakki-engine/rust_deep_facade_test.go` (112 lines)
- A `cmd/hyakki-engine/rust_dependency_test.go` (105 lines)
- A `cmd/hyakki-engine/rust_direct_cfg_audit_test.go` (53 lines)
- A `cmd/hyakki-engine/rust_external_grouped_test.go` (71 lines)
- A `cmd/hyakki-engine/rust_external_library_audit_test.go` (98 lines)
- A `cmd/hyakki-engine/rust_include_test.go` (152 lines)
- A `cmd/hyakki-engine/rust_inline_module_test.go` (209 lines)
- A `cmd/hyakki-engine/rust_nested_unqualified_test.go` (61 lines)
- A `cmd/hyakki-engine/rust_package_features_test.go` (65 lines)
- A `cmd/hyakki-engine/rust_parent_module_cfg_test.go` (98 lines)
- A `cmd/hyakki-engine/rust_reexport_test.go` (228 lines)
- A `cmd/hyakki-engine/rust_wildcard_cursor_test.go` (76 lines)
- M `internal/parse/extract/rust.go` (+25/-0)
- M `internal/parse/extract/rust_test.go` (+43/-0)
- A `internal/query/rust_binary_graph.go` (501 lines)
- A `internal/query/rust_binary_graph_test.go` (200 lines)
- A `internal/query/rust_cargo_target_audit_test.go` (100 lines)
- A `internal/query/rust_cfg.go` (321 lines)
- A `internal/query/rust_cfg_test.go` (200 lines)
- A `internal/query/rust_dependencies.go` (172 lines)
- A `internal/query/rust_dependencies_test.go` (85 lines)
- A `internal/query/rust_direct_cfg.go` (114 lines)
- A `internal/query/rust_direct_cfg_test.go` (44 lines)
- A `internal/query/rust_edition.go` (68 lines)
- A `internal/query/rust_edition_test.go` (22 lines)
- A `internal/query/rust_external_reexports.go` (237 lines)
- A `internal/query/rust_external_use.go` (113 lines)
- A `internal/query/rust_external_use_test.go` (32 lines)
- A `internal/query/rust_import_calls.go` (426 lines)
- A `internal/query/rust_import_calls_test.go` (84 lines)
- A `internal/query/rust_library_visibility.go` (264 lines)
- A `internal/query/rust_library_visibility_test.go` (29 lines)
- A `internal/query/rust_package_features_test.go` (54 lines)
- A `internal/query/rust_reexport_determinism_test.go` (28 lines)
- A `internal/query/rust_reexports.go` (645 lines)
- A `internal/query/rust_reexports_test.go` (34 lines)
- A `internal/query/rust_wildcard_import_test.go` (27 lines)

### Cross-language variable/value extraction (4)

- A `cmd/hyakki-engine/variable_languages_test.go` (66 lines)
- A `internal/parse/extract/value_pattern.go` (24 lines)
- A `internal/parse/extract/variable_languages_test.go` (89 lines)
- A `internal/parse/extract/variable_scope.go` (57 lines)

### Index/parse/graph/context core (29)

- A `internal/application/killed_refresh_test.go` (117 lines)
- A `internal/application/managed_project.go` (114 lines)
- A `internal/application/managed_project_test.go` (126 lines)
- M `internal/application/project.go` (+46/-22)
- M `internal/assist/composite.go` (+11/-0)
- A `internal/context/project_local_identity_test.go` (25 lines)
- M `internal/context/retrieve.go` (+12/-2)
- M `internal/context/service.go` (+48/-8)
- M `internal/doctor/doctor.go` (+21/-8)
- M `internal/doctor/doctor_test.go` (+53/-0)
- M `internal/graph/resolve.go` (+306/-20)
- A `internal/index/graph_root_test.go` (138 lines)
- M `internal/index/index.go` (+257/-138)
- M `internal/index/index_test.go` (+272/-10)
- A `internal/index/owner_position_test.go` (92 lines)
- A `internal/index/root_symlink_test.go` (256 lines)
- A `internal/index/rooted_parse_test.go` (59 lines)
- A `internal/index/snapshot_root_test.go` (74 lines)
- M `internal/index/version_test.go` (+184/-0)
- M `internal/index/walk.go` (+240/-43)
- M `internal/index/walk_gitignore_test.go` (+91/-0)
- A `internal/index/walk_gitwildmatch_test.go` (47 lines)
- M `internal/parse/detect.go` (+53/-9)
- M `internal/parse/detect_test.go` (+12/-0)
- M `internal/parse/extract/cpp.go` (+466/-9)
- M `internal/parse/extract/extract.go` (+3/-0)
- M `internal/parse/extract/go.go` (+118/-4)
- M `internal/wip/wip.go` (+50/-27)
- M `internal/wip/wip_test.go` (+53/-0)

### Embedding tokenizer Unicode tables/normalizer (13)

- A `internal/embed/bert_unicode_tables.go` (476 lines)
- A `internal/embed/unicode9/composition.go` (512 lines)
- A `internal/embed/unicode9/forminfo.go` (279 lines)
- A `internal/embed/unicode9/input.go` (109 lines)
- A `internal/embed/unicode9/iter.go` (458 lines)
- A `internal/embed/unicode9/normalize.go` (610 lines)
- A `internal/embed/unicode9/readwriter.go` (125 lines)
- A `internal/embed/unicode9/tables9.0.0.go` (7636 lines)
- A `internal/embed/unicode9/transform.go` (88 lines)
- A `internal/embed/unicode9/trie.go` (54 lines)
- A `third_party/unicode_categories/LICENSE` (19 lines)
- A `third_party/unicode_norm_9/LICENSE` (27 lines)
- A `third_party/unicode_norm_9/PATENTS` (22 lines)

### Knowledge store hardening (pinned lock, FIFO/secure file, proposals) (25)

- M `internal/knowledge/anchor.go` (+28/-3)
- A `internal/knowledge/anchor_fifo_test.go` (52 lines)
- M `internal/knowledge/anchor_test.go` (+53/-0)
- M `internal/knowledge/decision.go` (+61/-13)
- M `internal/knowledge/decision_transaction.go` (+6/-6)
- M `internal/knowledge/lint.go` (+81/-26)
- M `internal/knowledge/lint_test.go` (+60/-0)
- A `internal/knowledge/pinned_lifecycle_test.go` (275 lines)
- A `internal/knowledge/pinned_lock.go` (155 lines)
- A `internal/knowledge/pinned_lock_other.go` (13 lines)
- A `internal/knowledge/pinned_lock_platform_test.go` (16 lines)
- A `internal/knowledge/pinned_lock_replacement_test.go` (35 lines)
- A `internal/knowledge/pinned_lock_test.go` (109 lines)
- A `internal/knowledge/pinned_lock_unix.go` (18 lines)
- A `internal/knowledge/pinned_lock_windows.go` (20 lines)
- A `internal/knowledge/pinned_process_lifecycle_test.go` (126 lines)
- A `internal/knowledge/pinned_repository_test.go` (92 lines)
- A `internal/knowledge/project_list_limits_test.go` (33 lines)
- M `internal/knowledge/proposal.go` (+248/-22)
- A `internal/knowledge/proposal_cleanup_test.go` (45 lines)
- A `internal/knowledge/proposal_reserved_target_test.go` (22 lines)
- M `internal/knowledge/repository.go` (+54/-13)
- M `internal/knowledge/repository_test.go` (+57/-0)
- M `internal/knowledge/secure_file.go` (+7/-1)
- A `internal/knowledge/secure_file_fifo_test.go` (43 lines)

### C# (3)

- M `internal/parse/extract/csharp.go` (+31/-0)
- A `internal/parse/extract/csharp_owner_test.go` (29 lines)
- M `internal/parse/extract/csharp_test.go` (+15/-0)

### Java (records, constructors, owners) (7)

- M `internal/parse/extract/java.go` (+34/-4)
- A `internal/parse/extract/java_owner_test.go` (16 lines)
- M `internal/parse/extract/java_test.go` (+20/-0)
- A `internal/query/java_constructor_test.go` (30 lines)
- A `internal/query/java_initializer_scope_test.go` (31 lines)
- A `internal/query/java_nested_constructor_test.go` (30 lines)
- A `internal/query/java_record_constructor_test.go` (34 lines)

### Query core (find/def/refs/peek/span/call evidence/pagination) (20)

- A `internal/query/call_evidence_test.go` (798 lines)
- A `internal/query/call_syntax.go` (117 lines)
- A `internal/query/call_syntax_context_test.go` (51 lines)
- A `internal/query/call_syntax_extra.go` (70 lines)
- A `internal/query/call_syntax_extra_test.go` (96 lines)
- A `internal/query/call_syntax_more_test.go` (75 lines)
- A `internal/query/cursor_random_test.go` (87 lines)
- M `internal/query/definition.go` (+66/-2)
- A `internal/query/definition_nested_owner_test.go` (34 lines)
- A `internal/query/definition_qualified_limit_test.go` (40 lines)
- M `internal/query/definition_test.go` (+243/-0)
- A `internal/query/pagination_stale_audit_test.go` (290 lines)
- M `internal/query/peek.go` (+22/-3)
- A `internal/query/peek_byte_limit_test.go` (63 lines)
- A `internal/query/peek_regular_test.go` (17 lines)
- M `internal/query/query.go` (+1101/-48)
- A `internal/query/reference_boundary_audit_test.go` (108 lines)
- A `internal/query/rerank_validation_test.go` (45 lines)
- M `internal/query/span.go` (+5/-15)
- A `internal/query/span_invariants_test.go` (20 lines)

### Dart (4)

- M `internal/parse/extract/dart.go` (+25/-1)
- M `internal/parse/extract/dart_test.go` (+17/-0)
- A `internal/query/dart_calls.go` (52 lines)
- A `internal/query/dart_calls_test.go` (72 lines)

### Elixir (2)

- A `internal/query/elixir_calls.go` (49 lines)
- A `internal/query/elixir_calls_test.go` (25 lines)

### Review (root identity, locking, atomic persist, snapshot) (20)

- M `internal/review/capture.go` (+8/-1)
- A `internal/review/capture_root_identity_test.go` (31 lines)
- M `internal/review/git.go` (+10/-1)
- A `internal/review/git_root_linux.go` (22 lines)
- A `internal/review/git_root_linux_test.go` (84 lines)
- A `internal/review/git_root_other.go` (12 lines)
- A `internal/review/lease_identity_test.go` (79 lines)
- M `internal/review/persist.go` (+175/-27)
- M `internal/review/persist_device_other.go` (+3/-1)
- M `internal/review/persist_device_unix.go` (+11/-12)
- A `internal/review/persist_lock.go` (141 lines)
- A `internal/review/persist_rename_other.go` (21 lines)
- A `internal/review/persist_rename_unix.go` (41 lines)
- A `internal/review/persist_rename_unix_test.go` (97 lines)
- A `internal/review/persist_root.go` (55 lines)
- M `internal/review/persist_test.go` (+4/-4)
- A `internal/review/sandbox_lock_test.go` (162 lines)
- M `internal/review/service.go` (+46/-21)
- M `internal/review/snapshot.go` (+72/-20)
- M `internal/review/snapshot_test.go` (+142/-0)

### Store/schema/stats (15)

- M `internal/store/files.go` (+3/-0)
- M `internal/store/graph.go` (+460/-13)
- A `internal/store/indexed_source.go` (38 lines)
- A `internal/store/indexed_source_test.go` (80 lines)
- A `internal/store/parent_symbols_test.go` (66 lines)
- M `internal/store/queries.go` (+14/-2)
- M `internal/store/queries_test.go` (+19/-0)
- A `internal/store/receiver_delete_test.go` (44 lines)
- A `internal/store/reference_performance_test.go` (530 lines)
- M `internal/store/reset.go` (+9/-0)
- M `internal/store/schema.sql` (+17/-0)
- M `internal/store/stats.go` (+54/-15)
- M `internal/store/stats_test.go` (+113/-0)
- M `internal/store/store.go` (+107/-4)
- M `internal/store/store_test.go` (+69/-3)

### Go build-constraint SAT solver (vendored gini) (1)

- A `third_party/gini/LICENSE` (21 lines)

### Swift parser (Windows-portable fork, go.mod replace) (24)

- A `third_party/swift/LICENSE` (21 lines)
- A `third_party/swift/_keep.scm` (0 lines)
- A `third_party/swift/alloc.h` (54 lines)
- A `third_party/swift/array.h` (291 lines)
- A `third_party/swift/binding.go` (79 lines)
- A `third_party/swift/folds.scm` (35 lines)
- A `third_party/swift/go.mod` (3 lines)
- A `third_party/swift/grammar.json` (11 lines)
- A `third_party/swift/highlights.scm` (336 lines)
- A `third_party/swift/indents.scm` (122 lines)
- A `third_party/swift/injections.scm` (10 lines)
- A `third_party/swift/locals.scm` (21 lines)
- A `third_party/swift/nvimts__folds.scm` (35 lines)
- A `third_party/swift/nvimts__highlights.scm` (347 lines)
- A `third_party/swift/nvimts__indents.scm` (122 lines)
- A `third_party/swift/nvimts__injections.scm` (5 lines)
- A `third_party/swift/nvimts__locals.scm` (21 lines)
- A `third_party/swift/outline.scm` (66 lines)
- A `third_party/swift/parser.c` (540749 lines)
- A `third_party/swift/parser.h` (266 lines)
- A `third_party/swift/plugin.go` (79 lines)
- A `third_party/swift/scanner.c` (928 lines)
- A `third_party/swift/tags.scm` (51 lines)
- A `third_party/swift/textobjects.scm` (18 lines)

### Other (5)

- M `NOTICE.md` (+29/-0)
- M `go.mod` (+4/-0)
- M `go.sum` (+2/-0)
- M `internal/cli/format_test.go` (+3/-3)
- One modified test under the removed model-gateway package (not retained)

### Kotlin (2)

- M `internal/parse/extract/kotlin.go` (+149/-6)
- M `internal/parse/extract/kotlin_test.go` (+116/-1)

### Swift (2)

- M `internal/parse/extract/swift.go` (+44/-0)
- M `internal/parse/extract/swift_test.go` (+12/-0)

### Files only in baseline B

None (0).

### third_party (A-only)

See classes above; `third_party/` = gini, swift, unicode_categories, unicode_norm_9 (18 MB total).

## 7. Provenance caveats

- Baseline B is a clone whose `origin` is `/home/nero/Work/prowl-agent`; B itself lacks `173fc779…`. A's fork point `5ba05eb` is B's HEAD; all hyakki work is on top of v0.17.2, while the installed binary is v0.17.3 (newer than both).
- hyakki-app is a partial clone with a dead promisor, so git operations on missing historic blobs may fail; the working tree and reachable local objects used here were sufficient.
- Commit dates in hyakki-app are 2026-11-29/30 (author `sim <sim@local>`).