# Prowl code-intelligence recovery

This collection was gathered on 2026-12-10 and cut down the same day. It now keeps only source provenance for code intelligence: indexing, parsing, query, review and knowledge work, the Potion embedding models, and how other apps call the engine. It is a reference set. It is not merged into the root, and nobody has built or tested it.

The external CRUCIAL_1TB drive was mounted read-only. Source repositories, the drive and installed tools were not changed.

## What was removed

The model gateway, its provider and model routing, and the FreeLLMAPI-derived provider work were removed from Prowl for good. Every recovered copy of that work was deleted, not just set aside:

- Binaries: the installed v0.17.3 `prowl` backup and the dirty experimental Hyakki engine build, plus their build-metadata and help-output evidence.
- Git exports: the ref bundle of the standalone repository and the reflog-only delta bundle. Most of the reflog commits were gateway work.
- Upstream archives and snapshots: the public v0.17.3 source (gateway providers and a credential-probe fix) and `tri1129/prowl-fixes`. Their tarballs, compare JSON, branch lists and manifests are gone too.
- The full drive `prowl-agent` working-tree copy. Apart from the version stamp it matched baseline `5ba05eb`. Its one unique local document moved to `snapshots/drive-prowl-design-docs/`.
- Hyakki's `feat: import Prowl engine` commit patch (`09011e5`), a 55 MB full-tree import that included the gateway. To rebuild the import state, reverse-apply the six later scoped patches in `history/` to `snapshots/hyakki-app-engine/`.
- Two cached gateway patches from `~/.cache/tri1129/prowl-to-hyakki`.
- The Ryoku `prowl-bin` packaging recipes, which pinned the gateway-bearing release binary.
- The learned-router verdict report, which only assessed gateway model routing.
- The Rashin consoles' gateway proxy, systemd unit and provider/routing/activity UI.
- From the Hyakki integration copy: agent-provider adapters, usage and pricing code, translations, the lockfile and general packaging.
- Rashin's full WIP diff, which changed Rashin's own model gateway and unrelated app code.

## What is kept

| Path | Contents |
|---|---|
| `snapshots/hyakki-app-engine/` | The Hyakki Prowl fork as a delta from baseline `5ba05eb`: 277 added and 90 modified paths. Files identical to the baseline are left out. Covers language extraction and resolution (TypeScript/JavaScript, Go, Rust, C/C++, Python, Java, Ruby, Kotlin, PHP, C#, Dart, Elixir, Swift), query correctness, the index and build context, tokenizer and embeddings, knowledge and review hardening, the `cmd/hyakki-engine` JSON worker and the vendored Swift parser. Its gateway test change was dropped, and so were the gateway attributions in `NOTICE.md`. |
| `patches/hyakki-engine-vs-baseline.diff` | Diff of the 90 modified files against the baseline (`NOTICE.md` compared with the gateway sections removed). Added files exist only as whole files in the snapshot. |
| `history/hyakki-*.patch` | Six scoped Hyakki engine commits: ephemeral indexes, variable languages, vector drain, Go embedded fields, Python named expressions, Ruby singletons, Java records and knowledge lint. |
| `history/hyakki-server-integration.patch`, `patches/hyakki-upstream-fixes-server.patch`, `patches/hyakki-stash-to-head-engine.patch` | Hyakki server engine glue, a worker test race fix and the stash-to-HEAD engine delta. |
| `snapshots/hyakki-integration/` | 22 integration files: `hyakki code` CLI, the `hyakki_code_search` MCP toolkit, sandbox workspace guards, Prowl savings, the code-intelligence eval, the dev build test and the upstream-blob policy. Gateway entries were removed from the blob list. |
| `snapshots/hyakki-server-prowl/`, `hyakki-server-toolkit/`, `ryoni-prowl-bridge/` | Engine protocol and lifecycle, plus thin consumers of the code tools. |
| `snapshots/drive-legacy-paengine/`, `drive-goals-paengine/`, `patches/legacy-paengine/` | The legacy app's embedded engine with `potion-base-8M` and `potion-code-16M`, eight follow-up patches and normalized diffs against its September base. Covers bounded context encoding, an explicit workspace base, the embedded indexing API, review citation proofs, knowledge-decision recovery and precise-name symbol context. These use the old app's import paths. |
| `snapshots/drive-old-prowl-agent/` | The June indexer, an ancestor of the baseline. |
| `snapshots/hyakki-gio-index/`, `hyperion-accounts-index/`, `inspector-source/`, `rashin-cpp-initial-572b88d05/`, `hyakki-checkpoint-only/` | Copies of the Rashin/Hyakki index excerpts, including the initial C/C++ extractor and two Windows tests. |
| `snapshots/hyakki-gio-rank/`, `hyakki-gio-redact/` | Ranking and redaction dependencies of those excerpts, kept as they were found. |
| `snapshots/hyakki-gio-protocol/`, `hyakki-gio-core/`, `hyakki-gio-paths/` | Cut-down dependency excerpts. Only the declarations the index engines use were extracted, transitively; the source text and comments were kept. `Settings` keeps only its `Index` field. These are not verbatim copies. |
| `snapshots/legacy-prowl-wrappers/` | The Rashin `backend/prowl.go` CLI wrappers from land-sweep and land-sweep3. |
| `snapshots/rashin-wip-code-tools/`, `patches/rashin-wip-index-adjacent.{diff,status}`, `patches/rashin-wip.base` | Rashin's index code-tool wrappers. The WIP diff was cut to its index-adjacent sections: the deleted `mcp_code.go`, the index pages and `indexscope.go`. |
| `patches/cached-prowl-to-hyakki/0001-*.patch` | The setup fix that writes a bare semver into the Claude plugin manifest. Its CHANGELOG hunk was dropped. |
| `snapshots/installed-prowl-skill/`, `installed-hermes-prowl-plugin/` | Installed agent skills and the plugin for code search. |
| `snapshots/drive-prowl-design-docs/`, `drive-prowl-sdd-reports/`, `reports/` | Engine design and specification docs, the reference-repo research and read-only audits. Each audit begins with a sanitation note, because some of the artifacts it names are now gone. |
| `snapshots/hyakki-engine-experimental-fixture/` | Two small language fixtures: Go embedded fields and Python named expressions. |
| `evidence/` | Per-snapshot SHA-256 manifests (regenerated after pruning), refs, history listings, the index checkpoint record, changed-file lists, path inventories and scope. |

## Open integration work

Use the root as the common base. Adapt the Hyakki language and query work and the paengine fixes file by file, then verify each package with `-tags sqlite_fts5`. Do not apply any copy wholesale. The smaller Rashin/Hyakki index has a different architecture, and its excerpts are not standalone modules.

`consolidation/go.mod` (`module prowl-recovery`) keeps all of this source out of the root module. Snapshots that ship their own `go.mod` stay separate nested modules.

## Known limits and unresolved references

- The reports still mention artifacts that were deleted: bundles, binaries, the upstream archives, the full drive copy, the legacy app working-tree patch, the native-review URL patches, `prowl-history.txt` and the router verdict. Those names are now provenance only.
- The baseline commit `5ba05eb` and the SHAs in `evidence/baseline-*.txt`, `hyakki-app-refs.txt` and `hyakki-prowl-history.txt` stop resolving if the root history is rewritten.
- The 29.5 GB server backup `rootfs-main.tar.zst` on the drive was never streamed or audited.
- Literal matches that are not gateway code remain:
  - "gateway" in the Potion tokenizer vocabularies, which are model data.
  - An OpenRouter key-format comment in the paengine `redact.go`, which is a secret-detection pattern.
  - Third-party file names such as `gateway/run.py` in the SDD search-result fixtures.
  - Removal notes in these docs and the manifests.

## Checksums

`SHA256SUMS` covers every file in this directory except itself. It was regenerated after the last change. No verification run is recorded, because no bundles or archives remain to validate.
