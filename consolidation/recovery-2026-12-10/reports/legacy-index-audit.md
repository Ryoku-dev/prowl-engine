# Legacy index / Prowl-fork audit (read-only)

> Sanitation note (2026-12-10): artifact sizes and file counts below predate removal of the model gateway. See `../README.md` for the retained set.

Collected 2026-12-10. No builds, tests, source edits, or `prowl init`. Baseline = `/home/nero/Work/prowl-engine` (neur0map/prowl `5ba05eb922ff023e3cbc2b9a3768829179bca980`, v0.17.2) + its `consolidation/README.md`.

Companion artifacts (same dir, `local://`):
- `legacy-index-engine-changed-files.txt` — 343 changed files (252 new, 91 modified) in the Hyakki Prowl fork.
- `legacy-index-engine-vs-baseline.diff` — full `diff -ruN` baseline → fork (30,676 lines; sha256 `62901ace…0d42b0`).
- `legacy-index-sha256.txt` — per-file sha256 of the four small-index copies.

## 1. Headline finding

The README's "TypeScript/language additions" are NOT in the small Rashin/Hyakki index (`internal/index/extract` is a regex line scanner + a Go-AST/C-family extractor; TS is only `lines.go` regex). They are in a **full Prowl fork vendored in Hyakki**:

**`/home/nero/Work/hyakki-app/packages/prowl-engine/`** (module still `github.com/neur0map/prowl`, Go 1.26.4), repo `/home/nero/Work/hyakki-app` (`github.com/Ryoku-dev/hyakki`), HEAD `b3dfb2c3794d6ab33e9b2b6016bd38ad2c6146ec` (main, behind origin/main by 61).

- Not mentioned in consolidation/README.md at all (it only names `/home/nero/Work/hyakki` which no longer exists; actual dir is `hyakki(GIO)`; and `/home/nero/Work/rashin-rework` which no longer exists).
- Provenance is self-documented: `packages/prowl-engine/NOTICE.md` ("originated from neur0map/prowl at commit 5ba05eb… and includes Hyakki integration changes") and `/home/nero/Work/hyakki-app/.vite-hooks/prowl-upstream-blobs.json` (repository + commit 5ba05eb + 727 blob ids of files left byte-identical to upstream). It is therefore the **same baseline commit** as prowl-engine → clean 3-way: baseline vs fork.
- Engine package is **clean in git** (no uncommitted changes under `packages/prowl-engine`; only untracked `docs/superpowers/` in hyakki-app, unrelated). No `.git` of its own; history lives in hyakki-app git.
- Verified by hashing: of 727+ upstream blobs, 727-3 byte-identical; fork differs in **343 files**: 252 new, 91 modified (57 non-test modified). `cmd/prowl`, CLI, MCP, parse grammars (other than listed below) are unchanged; Hyakki uses a new binary `cmd/hyakki-engine` (server looks for `hyakki-prowl-engine`, `apps/server/src/prowl/ProwlBinary.ts:61`).

### Commits that touch the fork (hyakki-app main)
| commit | date | subject |
|---|---|---|
| 09011e5fcb | 2026-11-29 | feat: import Prowl engine (already ≈250 files diverged from 5ba05eb; includes manifest, policy hooks) |
| d6ce95b47c | 2026-11-29 | fix(engine): index Java records and sandbox knowledge lint |
| 762e85de4f | 2026-11-29 | fix(prowl): attribute Ruby singleton methods to their class |
| 9e89def0b4 | 2026-11-29 | fix(prowl): index embedded Go fields |
| 886a336fac | 2026-11-29 | fix(prowl): index Python assignment expressions |
| 27d8c51c79 | 2026-11-29 | test(prowl): verify Python assignment indexing |
| 16bc666d63 | 2026-11-30 | feat: dashboard, Yokai teams… (vector drain / managed_project / hyakki-engine main edits, 5 files) |
Only 7 commits on this path; `git diff 16bc666d63 HEAD -- packages/prowl-engine` is empty (later commits don't touch it). Branches `hyakki/upgrade-advanced-workflow-gui` and `upstream-fixes` (+worktrees under `/home/nero/.hyakki/worktrees/hyakki-app/*`) have **no** engine differences vs main (upstream-fixes touches 1 unrelated file). Stash `stash@{0}` "lint-staged automatic backup (97aa2645)" exists (not inspected for engine content). Many "hyakki/t3 checkpoint" refs exist in hyakki-app (e.g. `refs/hyakki/orchestration-v2/checkpoints/OGY1OWM3…/ordinal/31,32` touch the engine dir) — all are snapshots of the same line of work, not distinct work.

### Distinct language/index features added vs baseline (counts = changed lines in `internal/parse/extract/<lang>.go`)
Paths below are under `/home/nero/Work/hyakki-app/packages/prowl-engine/internal/`.
- **TypeScript/TSX** (150 lines): `parse/extract/typescript.go` (+`typescript_enum_test.go`, `typescript_test.go`): function overload signatures, enum members (incl. string-literal names), `namespace`/internal modules as `module` symbols with owners, method/property signatures in interfaces and `declare class`, `#private` members, class/interface/namespace member owners (`Parent`,`ParentOffset`,`NameOffset`), `declare` ambient variables, destructuring patterns (`value_pattern.go`), `export … from` and `import()` edges, `require()` edges with shadow checks (`javascript_scope.go`, `require_shadow_test.go`), local-vs-module variable scope (`variable_scope.go`). Query side: `query/js_import_alias.go`, `query/js_reexport.go` (tsconfig-style aliases/workspace packages/re-exports), test `index/ts_module_extensions_test.go` (.mts/.cts impact; .mts/.cts detection itself already exists in baseline detect.go).
- **JavaScript** (53): `javascript.go`, `javascript_scope.go`, `js_string.go` (+tests: dynamic import, string/fields).
- **Python** (109): walrus/`:=`, loop & `with … as` targets, aliased and `from … import` edges, owners; `detect.go` adds `.pyi`/`.pyw`; shebang detection rewritten (env/-S/-i/-u handling, node/ruby/php, versioned python). `query/python_import_calls.go`; tests `python_*_test.go`.
- **Go** (121): embedded fields, build constraints (Gini SAT solver, `third_party/gini`), `index/go_build_context.go`, `go_receiver_context.go`, `store/go_receivers.go`, `store/go_modules.go`, new `internal/gomod/*` (go.mod/go.work/replace/require resolution), `query/go_import_calls.go`, raw imports, `+module` tests.
- **Rust** (25 extractor; large query side): `query/rust_*.go` (cfg evaluation, edition, Cargo package features, binary targets graph, dependencies, external `use`, re-exports incl. cross-crate, library visibility, wildcard imports) with ~25 test files; cargo feature API surfaced in Hyakki `tools.ts`.
- **Java** (38): records, constructors, nested/initializer owners (`query/java_*_test.go`). **Ruby** (126): singleton methods→class, require. **PHP** (85): dependencies. **Kotlin** (150), **Swift** (43; vendored parser `third_party/swift`, scanner.c), **Dart** (26; `query/dart_calls.go`), **C#** (31; owner tests), **Elixir** (query-side `query/elixir_calls.go`).
- **C/C++** (461 lines, biggest): `cppcommands/` (compile_commands.json parsing, `#if` condition evaluation + cache), `cppcontext/`, `graph/cpp_context.go`, `graph/cpp_forced.go`, `index/cpp_context_probes.go`, `index/cpp_include_cache.go`; header context, forced includes, macro include, typedef scope, probe-root tests; `detect.go` adds `.h++ .ipp .tpp .inl`.
- **Cross-language/query**: `query/call_syntax*.go`, `definition.go`, `span.go`, `peek.go` (byte limits, regular-file checks), reference cursor pagination + stale-audit tests, `sourcefilter/`, `rootcwd/`, root-symlink/snapshot-root handling.
- **Index/walk**: ancestor `.gitignore` loading (`index/walk.go`, `walk_gitwildmatch_test.go`), git wildmatch.
- **Embed**: BERT/Unicode-9 normalization (`embed/unicode9`, `bert_unicode_tables.go`, `third_party/unicode_norm_9`, `third_party/unicode_categories`), segmented vectors tests.
- **Knowledge/review hardening (non-language)**: `knowledge/pinned_lock*.go`, `secure_file.go`, FIFO tests, `anchor.go`, `proposal.go`, `lint.go` (sandboxed); `review/` persist locks, Linux git-root, rename helpers; `boundedio/reparse_decode.go`.
- **Hyakki integration** (not upstream-candidate): `cmd/hyakki-engine/*` (54 files; ephemeral indexes, review state, language owner/dep tests), `application/managed_project.go`, TS wiring in `/home/nero/Work/hyakki-app/apps/server/src/prowl/*` (ProwlBinary/Engine/Service/Worker/Savings/http) and `apps/server/src/mcp/toolkits/prowl/{tools,handlers}.ts` (tool `hyakki_code_search`), `.vite-hooks/prowl-upstream-blobs.json`, `.vite-hooks/policy.mjs`.

Full lists: `legacy-index-engine-changed-files.txt`; by-dir new-file counts: query 55, cmd/hyakki-engine 54, index 33, parse/extract 24, knowledge 15, review 11, gomod 11, store 10, cppcommands 8, third_party/swift 6, rootcwd 4, graph 4, application 3.

**Preserve (priority):** the whole `/home/nero/Work/hyakki-app/packages/prowl-engine/` tree (+ `.vite-hooks/prowl-upstream-blobs.json`, `apps/server/src/prowl`, `apps/server/src/mcp/toolkits/prowl`) at hyakki-app commit `b3dfb2c3794d6ab33e9b2b6016bd38ad2c6146ec`. Best as `git diff`/`git format-patch` of the 7 commits on that path or the diff artifact above. Language fixes upstreamable independently: TS/JS, Python, Go, Rust, C/C++, Java/Ruby/PHP/Kotlin/Swift/Dart/C#/Elixir; hyakki-engine is Hyakki-specific.

## 2. Small Rashin/Hyakki index (Go, regex-line + Go AST + C-family; NOT tree-sitter)

Four copies of `internal/index` (bm25, embedding, engine, git, graph, query, registry, search, store, walk, `embed/`, `extract/{cfamily,chunk,go,lines,types}.go`):

| location | state |
|---|---|
| `/home/nero/Work/hyakki(GIO)/app/internal/index` | newest; **uncommitted** `engine.go` (+`closed` guarded by `mu` in `Close()`; comment) and `index_test.go` (+139 lines) |
| `/home/nero/Work/hyperion-accounts/ryoku/rashin/internal/index` | identical to consolidation `rashin-index` (every file; embed model sha256 `2a182d50…3449` same as GIO). Tracked at hyperion-accounts HEAD `2cc2d6634` (branch accounts-beta), index path clean there; last index commits `572b88d05` (C/C++), `e0c89c660`, `db6b74969` |
| `prowl-engine/consolidation/rashin-index/ryoku/rashin/internal/index` | byte-identical to hyperion-accounts copy |
| `prowl-engine/consolidation/hyakki-index/index` | byte-identical to GIO working tree (verified `diff -rq` empty) |

- GIO vs hyperion-accounts/rashin-index: only `engine.go` and `index_test.go` differ (the concurrency fix + tests). Patch `consolidation/patches/hyakki-index-working-tree.patch` sha256 `849ce442…c79f3` == current `git diff HEAD -- app/internal/index` sha256 → **consolidation is current; nothing newer in the index dir**.
- `/home/nero/Work/rashin` (git, 4 commits, HEAD `1321f57`, clean, refs main/origin/main only): has **no** `internal/index` and no `extract`; `internal/` = app, artifacts, attachment, client, collections, config, cron, gitgraph, grammar, hostrule, llm, memory, paths, protocol, prompts, safehttp, writing. Module renamed `github.com/Ryoku-dev/rashin`; `internal/grammar` differs from the others in ~835 files only by import-path rewrite (`ryoku-rashin/…` → `github.com/Ryoku-dev/rashin/…`), not content [INFERENCE from sampled diff]. Nothing index-related to preserve there.
- `/home/nero/Work/rashin-rework` and `/home/nero/Work/hyakki` do not exist (README paths stale). `/home/nero/Work/rashin-rework-accounts` is a Cloudflare worker (TS accounts service), unrelated. No `ryoni*` path exists under Work. Commits `db6b74969…` and `572b88d05` exist in object stores of hyperion, hyperion-accounts, ryoku-arch, gate-carlos (README's "source" is recoverable from any).
- Language coverage in the small index: AST Go; C/C++ (`cfamily.go`); regex line symbols for python, js/ts, rust, lua, bash, fish, qml, markdown, json, yaml/toml/ini, css, kdl (`extract/lines.go`, ext map `extract/types.go:46-76`). No TS improvements beyond regex.

## 3. hyakki(GIO) repo state (`/home/nero/Work/hyakki(GIO)`)

- Branch main, HEAD `6e31dee`; only 2 commits. Huge staged+unstaged tree (Oni/cmd/hyakki etc., out of scope). Prowl-relevant uncommitted: index `engine.go`, `index_test.go` (see above) and **grammar** `app/internal/grammar/lint/group.go` (adds `sync.Mutex` to `unitCache` get/put) and `grammar/grammar_test.go` (`TestConcurrentCheck` compares results across 3 sentences). Grammar is the writing-assistant linter, not Prowl; this concurrency fix is NOT in rashin/hyperion-accounts copies (grammar differs there only in those 2 files vs GIO for hyperion-accounts). Consolidation patch covers only `internal/index`, not grammar → grammar patch not preserved; extract: `git -C "/home/nero/Work/hyakki(GIO)" diff HEAD -- app/internal/grammar` (small).
- `app/vendor/…/docs/lithic/library/go/kit/tracked.go` modified and `go.yaml.in/yaml/v3` vendored (unrelated).
- Refs: `refs/hyakki/orchestration-v2/checkpoints/YTA3MzM2…/ordinal/0–14` (Nov 30–Dec 1) and `refs/t3/orchestration-v2/checkpoints/*` (9 refs, Nov 28). All 24 checkpoints carry the identical `app/internal/index` tree `635d9ea05f32a78679b770a3e1dbbe4e54e83a4f` (= current working-tree index incl. locking fix; HEAD tree is `4f7b0952…`). Checkpoint ordinal 14 equals working tree for index+grammar. Checkpoints add no index variants. Index dirs `.git/hyakki-checkpoint-indexes/`, `.git/t3-checkpoint-indexes/` are temp git index files.
- `.prowl/` (index.db, config.toml, rules.toml, setup-applies.json) is gitignored local state (do not copy). `AGENTS.md` has a prowl-agent block; `.mcp.json`, `.omp` present.

## 4. Other Prowl locations seen (not deeply audited)
- `/home/nero/Work/prowl-engine` — baseline (clean except untracked `consolidation/`).
- `/home/nero/Work/ryoku-arch/release/packages/prowl`, `ryoku-arch/void/packages/srcpkgs/prowl`, `gate-carlos/release/packages/prowl-agent`, `.ryoku-arch-clone.X9Uvs9/…/prowl-agent` — packaging (parent/others to inspect).
- `/home/nero/Work/.prowl` (1.1 GB `index.db-wal`, knowledge/, proposals/) — local state, do not copy blindly.
- `/home/nero/Work/hyakki-prowl-test-tmp` — temp (combined.*, git-index.*).
- Installed binary `~/.local/bin/prowl` reports v0.17.3, module version `v0.0.0-20261105065217-173fc779b170` (build revision not found in hyakki-app or baseline objects; baseline HEAD is v0.17.2 — newer than baseline).

## 5. Gaps / caveats
- Consolidation README gives wrong source paths (hyakki → `hyakki(GIO)`; rashin-rework → recoverable from ryoku repos / hyperion-accounts tree) and omits the hyakki-app engine fork entirely; its "open decisions" about index/extract improvements are moot compared with the fork's much richer, tree-sitter-based extractors (tests exist in fork but were not run).
- `ryoni`/`rashin-rework` directories do not exist; external disk handled by another agent.
- Not verified: that the fork builds or its tests pass; whether upstream prowl (post-5ba05eb, installed v0.17.3) already fixed overlapping items; contents of hyakki-app `stash@{0}`.
