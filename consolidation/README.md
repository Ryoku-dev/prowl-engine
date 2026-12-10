# Consolidation provenance

This folder keeps reference source and evidence for Prowl's code intelligence: the lexical, structural and semantic index, the language extractors, query, review and knowledge, and the bundled Potion embedding models. Nothing here is built into the product. The root repository is the runnable code-intelligence engine.

The model gateway, its provider and model routing, and the FreeLLMAPI-derived provider work were removed from Prowl. Every recovered copy of that work was deleted from this folder: binaries, Git bundles, upstream archives and snapshots, cached gateway patches and gateway trees. The remaining snapshots and diffs were pruned to code intelligence. `recovery-2026-12-10/README.md` lists what was removed and what was kept.

The root was first collected on 2026-11-28 as a standalone local clone of `/home/nero/Work/prowl-agent` at `5ba05eb922ff023e3cbc2b9a3768829179bca980` (v0.17.2). That commit is the baseline the recovered forks were compared against. Indexes, credentials and local runtime state were not copied.

## Contents

- `rashin-index/` is the Rashin index from Ryoku commit `db6b74969a191dfa410166594911e1f262d3a217` (2026-11-12), including the C/C++ extractor added in `572b88d05`. Source: the `/home/nero/Work/rashin-rework` Git history. It is a reference excerpt, not a standalone module.
- `hyakki-index/index/` is the later working-tree snapshot of `/home/nero/Work/hyakki/app/internal/index`, last committed at `aca899cf0fe21a95f75b053af21909ef94782fcd` (2026-11-21). It includes the uncommitted engine locking fix and the tests recorded in `patches/hyakki-index-working-tree.patch`. It uses its own interfaces and storage and has not been ported to the root.
- `recovery-2026-12-10/` holds the code-intelligence recovery from 2026-12-10:
  - The Hyakki fork's language and query delta.
  - The legacy embedded-engine (paengine) fixes.
  - Integration glue.
  - Small index excerpts with their dependencies and models.
  - Design docs and audits.
- `go.mod` declares `module prowl-recovery`. It keeps this source out of the root module, so `go list ./...` at the root skips it. Snapshots that ship their own `go.mod` are separate nested modules.

## Removed from the earlier collection

- The legacy Prowl app working-tree patch: a rebrand plus an analytics route, not engine work.
- The seven native-review worktree patches: wrong repository-URL rewrites with no code-intelligence content.
- `prowl-history.txt`: a ref and log listing of the root repository.

## Open decisions

The Rashin/Hyakki index and the root have different architectures. The concurrency fix and extractor improvements need a file-by-file comparison and adaptation before they can be included. Nothing here claims they are integrated or compatible. Original trees and databases remain where they were found.

## Verification

On 2026-11-28, `cmd/prowl` was built with `CGO_ENABLED=1 go build -tags sqlite_fts5`, and targeted tests for `internal/embed`, `internal/parse`, `internal/query` and `internal/application` passed. That run was against the pre-removal root. No builds or tests were run on this folder's contents.
