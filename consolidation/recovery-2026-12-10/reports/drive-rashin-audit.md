# Drive Rashin/index audit (read-only; no source edits, builds, tests, extraction)

> Sanitation note (2026-12-10): the Rashin WIP diff was cut to its index-adjacent sections (`patches/rashin-wip-index-adjacent.*`). The full WIP diff, which also changed Rashin's model gateway and unrelated app code, was deleted. See `../README.md`.

Scope: /run/media/nero/CRUCIAL_1TB, local repos /home/nero/Work/ryoku-arch (git history, safe.directory=*, GIT_OPTIONAL_LOCKS=0),
/home/nero/Work/hyakki(GIO), baseline /home/nero/Work/prowl-engine/consolidation.

## Bottom line
- There is ONE distinct embedded Rashin/Hyakki index engine lineage (Go, `ryoku/rashin/internal/index`, 24 files), plus one
  uncommitted working-tree delta in hyakki(GIO). Both are ALREADY preserved byte-for-byte in the baseline.
- No TypeScript-specific extractor/parser additions exist anywhere audited. TS/JS is handled only by regex line extractor
  (`extract/lines.go`, case "javascript","typescript"; ext .ts/.tsx in `extract/types.go`; test sample.ts in extract_test.go),
  identical in all index trees from db6b749 on. Languages: go (go/ast), c/cpp (cfamily.go, commit 572b88d05), py, js/ts, rs, lua,
  bash, fish, qml, kdl, md, json, yaml/toml/ini, css.
- The drive working trees named in the request contain NO index engine source (see table). Nothing unique to rescue from them
  for the index, except the dependency gap below.

## Index tree identities (git tree OIDs of ryoku/rashin/internal/index in /home/nero/Work/ryoku-arch)
| tree | commits | notes |
|---|---|---|
| 0dca9d207a79 | 566f7c3e6 (2026-11-10 rebuild as opt-in daemon) | 23 files, original |
| b022367 (b022367a4a6a) | 572b88d05 (2026-11-11 C/C++ + index holds) | +cfamily.go (762 lines), +171 extract tests, +110 index tests, store/query changes. UNIQUE: richer chunk.go with own regexp redaction (RedactSource/Redact/RedactChunks), self-contained BM25 in bm25.go, larger search.go |
| 03540e5909fd | 09d70f946, e0c89c660 (2026-11-12 team lock) | chunk.go/extract tests (-62 lines) trimmed |
| 4f7b0952b20d | 390755d38, db6b74969 (2026-11-12), 7f1001358 (WIP base), 4eb387771, c4080085f (bar/series bundle), 5ab2a79, a57b280, 0404825, 3420ea9, 5a5a841, 24f15a7, 7dc3b34, ba89038 (20261118 bundle heads), aca899c/HEAD 6e31dee of hyakki(GIO) (app/internal/index), 67afe0008^ | FINAL committed tree. == baseline consolidation/rashin-index (24 blobs identical) |
| 635d9ea05f32 | 24 hyakki orchestration/t3 checkpoint commits in hyakki(GIO) (e.g. 6950c4e..30b34e6) | == hyakki(GIO) working tree == baseline consolidation/hyakki-index/index (24 blobs identical). Differs from 4f7b095 only in engine.go (1b611fd -> 0e19aee: Engine.Close takes e.mu when setting closed; comment) and index_test.go (b44cf26 -> e530e6c, +139 lines) |
Deleted from rashin in 67afe0008 (2026-11-21) / 092fdbf1c (2026-11-25, "Replace Rashin and Theia with Hyakki"); `ryoku/rashin/internal/index` absent after.
Local branches containing the history: rashin-rework (tip f28440e09, 2026-11-22), hyperion, accounts-beta, hub-rethink, etc.

Dedupe: 4f7b095 and 635d9ea are the only two trees needed; 0dca9d2, b022367, 03540e5 are historical ancestors.
Recoverable only from git: `git -C /home/nero/Work/ryoku-arch show 572b88d05:ryoku/rashin/internal/index/<file>`.
Per-file blob ids (final hyakki WT 635d9ea): bm25.go 2c2b382, embed/bundle.go fbb4b67, embed/embed.go e459fac, embed_test 12469cb,
model.safetensors d0b5af8, tokenizer.json d584ca0, safetensors.go a377727, wordpiece.go 94b8fec, embedding.go 268f601, engine.go 0e19aee,
extract/cfamily.go 3ec89ce, chunk.go 318fc0c, extract_test c899128, go.go e8744fd, lines.go 0e6b7a8, types.go 3f2c39e, git.go 70ac91a,
graph.go 555b57f, index_test e530e6c, query.go 3de64bb, registry.go 29740aa, search.go 7493dfc, store.go a5c215c, walk.go 0dcc01c.

Parent's six inspector-ops source-proof copies: reported byte-identical to each other and to GIO except old engine.go/index_test.go
(= tree 4f7b095 vs 635d9ea). Consistent with the above; not re-verified by me.

## KEY GAP: dependencies NOT in baseline excerpts
The index at 4f7b095 imports (module ryoku-rashin): internal/rank (BM25Term, SplitIdentifier, TermCount), internal/redact (Patterns),
internal/protocol, internal/paths, internal/core (core.Indexer, in GIO engine.go), and ryoku-i18n. Baseline rashin-index/hyakki-index
include none of them, so they are not standalone. Preserve if porting:
- rank/ (bm25.go fuse.go rerank.go tokens.go vector.go): tree dbad5e324248 at db6b74969, 70dae3a1d, 67afe0008^, and hyakki(GIO) HEAD app/internal/rank (blobs c240cef 4c521db a703fa3 7a25ea5 85e89a8). Identical everywhere.
- redact/ (learn.go redact.go redact_test.go): ce7f2f603456 at db6b74969; 775084953f35 at 70dae3a1d/67afe0008^/hyakki(GIO) (blobs 8af8032 2089b19 5de06f7). Later version = +3/-1 lines redact.go, +1 test.
- In 572b88d05 the equivalent redaction/BM25 code was INLINED in index (extract.RedactSource, bm25 math); commit 09d70f946/db6b749 moved it out. Only existing copy of that inline form is git history.

## Drive locations audited
| path | finding |
|---|---|
| Work(12-2026)/rashin-rework | worktree (11186 files; .git -> /home/nero/Work/ryoku-arch/.git/worktrees/rashin-rework, MISSING/broken). No ryoku/rashin dir, no index source/cfamily.go/bm25.go (post-detach Hyakki state, mtimes Nov 21). Contains .prowl/{config.toml,rules.toml,index.db (427,499,520 B, Nov 25),index-refresh.lock}. config.toml: languages=["auto"], [ai] ollama provider, assist_model ornith:latest, ignore list. index.db is a Prowl runtime DB, not inspected/copied. Matching branch `rashin-rework` exists in local ryoku-arch repo (f28440e09). Worktree HEAD unknown (gitdir gone); my full-file hash comparison failed because of the broken .git (git hash-object refuses) -> NOT done |
| hyperion-consolidation-20261119/rashin-wip.{base,diff,status}, rashin-wip-untracked.tar, bar-series-prerebase.bundle | base 7f1001358b647e2c49c275a69bdacfb8f34371ad (2026-11-18 "i18n: catalogue the Theia, Rashin and Settings strings"), index tree there = 4f7b095. diff: 571 files (sha256 ee68c79f...fabacc? see below). NO change to ryoku/rashin/internal/index. Index-adjacent only: daemon/indexscope.go (comment-only), app/pages/index/{page,collections}.go (Gio UI: sheet/reveal), cmd/rashin/mcp_code.go DELETED (code tools search/find/def/references/outline/impact/peek over protocol.MIndex*), replaced in untracked tar by internal/engine/tools/code/{code.go,code_test.go,git.go} (indexTool wrappers over protocol.MIndex*, search mode hybrid/lexical/semantic) + internal/daemon/toolhost.go (agentIndex gate -> agentIndexCall). tar: 302 entries, listed with `tar tvf` only (secret-like names: internal/command/secret.go, secretcmd.go, llm/tokens.go = code, not credentials; nothing extracted). bundle: heads bar/series c4080085f, prereq 4eb387771; all commits present in local ryoku-arch, index tree 4f7b095 |
| hyperion-consolidation-20261118 (branches.bundle, MANIFEST.txt, *.diff, *.tar) | out of stated scope but checked: bundle heads hub/maximal 5ab2a79, sight/screen-ai a57b280, hyperion 0404825 all present locally, index tree 4f7b095. Nothing index-unique |
| land-sweep/ryoku/rashin (130 files), land-sweep3 (165), ryoku-perf (354), ryoku-shima (336) (+ryoku-cachy 75, ryoku-on-nixos 126 checked) | OLD Rashin = Go backend (vault reindexer `backend/index.go` writing system/desktop/packages vault docs, hermes, acp, ask, habits...) + skills/systemd; perf/shima add web (Svelte+TS console, pnpm), app, usage, wiki. NO internal/index, no extractor, no embeddings. Prowl-related only as wrappers: backend/prowl.go and its test (all), plus perf/shima/land-sweep3 HTTP clients and a Svelte console for the removed Prowl product surface. None is language indexing. Only the land-sweep and land-sweep3 CLI wrappers `backend/prowl.go` and `prowl_test.go` are retained |
| /run/media/nero/CRUCIAL_1TB/ryoku-arch | June 2026 snapshot; .git blanked (HEAD/config/packed-refs/pack files 0 bytes -> not a usable repo). No rashin/prowl/index source (only iso/opencode.json string mentions). No TS additions. Nothing to rescue |

## TypeScript / other-language additions or fixes located
- None beyond the baseline. Git: `log --all -S typescript -- ryoku/rashin ryoku/hyakki` hits only unrelated commits (db9c0c79a Harper, c85e2a670/a4b86d1f3 skill sets, 572b88d05 (cfamily test strings), 566f7c3e6, 91e6ec578 Prowl console, dbe1d37be Svelte console, 244995a1e/67afe0008 deletions).
- Only language-extractor commit: 572b88d05 (C/C++), already in baseline. Locking fix (Engine.Close/closed under e.mu) only in hyakki(GIO) working tree and checkpoints, already in baseline patch.

## Explicit gaps
1. rashin-rework drive worktree HEAD unknown; tracked/untracked state vs branch tip f28440e09 not compared (broken gitdir). Compare by manual hash vs `git ls-tree -r rashin-rework` if needed. It contains no index source regardless.
2. Full-drive search for other copies of cfamily.go/wordpiece.go/safetensors.go (find-3) was cut off by the request to bound scope; earlier `find -path '*internal/index'` (timed out at 200 s) only found prowl-agent / prowl / prowl-goals-green-pins (Prowl's own, unrelated lineage, plus .git/prowl/reviews snapshots) .
3. 4f7b095 vs 635d9ea trees were compared by blob hash only; model.safetensors (16.5 MB, blob d0b5af8) identical in all.
4. Dependencies (rank, redact, core, protocol, paths, i18n) are only evidenced from git history at paths above; core/protocol/paths trees not hashed.
5. Not diffed: perf vs shima rashin backends; rashin-wip.diff content outside index-adjacent files.

Hashes (sha256): rashin-wip.base 3460c2e6c94f146cf91a5525314debd66c4e1acbfe4c149f1217d8d8b7bc148d; rashin-wip.diff ee68c79f5d17c5ae21f5673ecb34c160a7f7a0f2a0e0d0c925a020cd44fabacc;
rashin-wip.status 61a1db39337189801fabe793f34092c304aa70d935dbc412c6eb9e6003ee699b; bar-series-prerebase.bundle 5d90d3ad6e9d3a6223b183b0d4ab974144d141a1c4ac68f48a466925abdaaf8a.
(rashin-wip.base hash is of file contents = the line `7f1001358b64...`; the .base file is 41 bytes.)

## Addendum: full-drive filename search completed (supersedes gap 2)
`find` over /run/media/nero/CRUCIAL_1TB (pruning node_modules, .git, ISOs, Media, Installers, Server-Backups) for cfamily.go / wordpiece.go / safetensors.go
returned only Prowl's own embed copies (`internal/embed/` or `internal/paengine/internal/embed/`) in Work(12-2026)/{prowl,prowl-goals-green-pins,prowl-agent and its 7 .worktrees/native-*};
20 hits, 0 cfamily.go. So no on-drive working tree outside git history carries the Rashin/Hyakki index (extract/cfamily.go) source.
(Those Prowl embed copies are the already-baselined Prowl lineage, not hashed here.)
