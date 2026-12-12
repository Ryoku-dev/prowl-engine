# Architecture

Prowl is a local code-intelligence binary with centrally managed per-worktree
SQLite source indexes and a separate global brain catalog. It answers through
shell commands, an MCP stdio server, and an LSP stdio server. Queries run
in-process; no daemon is required. Bare invocation prints the command reference.

Git repositories, supported linked worktrees, and recognized manifest projects
are discovered automatically, without `prowl init` or repository-local source
cache writes. Unknown markerless folders require explicit attachment. Home,
filesystem, mount, and brain-storage roots are never implicitly projects.

Shell commands are the recommended code-intelligence path: an agent runs
`prowl find foo` (or `overview`, `impact`, `changed`, ...) and gets a cited,
token-lean answer with no server to start and none of MCP's upfront per-call
tool-schema cost.
Output defaults to TOON (Token-Oriented Object Notation): uniform result arrays
collapse to one header plus CSV-style rows, which models read more cheaply than
JSON. `--json` switches any command to JSON, the shape MCP also returns.

## Packages

```
cmd/prowl            entry point (cobra); bare invocation prints help
internal/parse       Tree-sitter grammar loading and per-language extractors
internal/graph       include / exec / resource resolution and role inference
internal/index       ignore-aware walk and hash-based incremental indexing
internal/store       SQLite schema, FTS5, sqlite-vec, graph reads (blast-radius CTE)
internal/query       structural queries and hybrid/semantic search
internal/review      deterministic Git capture, review planning, bounded units, durable plan state, and report checks
internal/revieweval  developer-only corpus preparation, trial collection, frozen scoring, and shipping gates
internal/doctor      health checks (cycles, conflicts, hotspots)
internal/mcp         MCP stdio server
internal/lsp         Language Server (stdio) for editors (definition, references, hover, ...)
internal/cli         indexing, read-only queries, status/doctor, review, update, hidden serve/lsp, TOON/JSON formatting
internal/config      per-project config.toml / rules.toml and a global ~/.config/prowl-agent/config.toml that remembers the semantic tier and backend
internal/workspace   automatic boundaries, stable project/worktree identity, managed paths, legacy migration
internal/embed       in-process static embedder: bundled model2vec model + WordPiece tokenizer (semantic search, no setup)
internal/assist      explicitly configured optional generation / rewrite / rerank helper; never replaces bundled source embeddings
internal/learning    shared observation validation/folding, freshness, feedback, expiry, and handoffs
internal/brain       global scoped catalog/events, replay barriers, consolidation, privacy, retention
internal/knowledge   canonical OKF notebook, durable editable notes, optional reviewed-policy proposals
internal/context     hybrid recall, pinned evidence, shared batches, and complete-response budgets
internal/artifact    scoped retained output and exact bounded recovery
internal/traverse    bounded typed relationships and structural community orientation
internal/companion   pinned optional static models, license gates, and local evaluation
internal/modelcache  bounded derived-data caches and explicitly enabled encrypted vector storage
internal/netpolicy   shared HTTP/DNS/actual-dial destination and credential-endpoint policy
internal/evidence    shared provenance, hash and coverage DTOs; never authorization
internal/research    temporary external evidence, exact recovery, replay barriers and linked lesson purge
internal/remotegit   bounded native Git v2 snapshots, scoped object cache and explicit materialization
internal/gitevidence immutable local Git source/history/provenance and parsed comparisons
internal/browser     isolated browser lifecycle, typed actions and guarded network proxy
internal/docs        shared HTML extraction, bounded crawler and atomic documentation generations
```

## How it works

1. **Walk and parse.** `index` walks the project, skipping ignored paths. Each
   file is parsed by the matching Tree-sitter grammar (or a line-based reader for
   config formats without a grammar) into symbols, resources, and raw edges.
2. **Resolve the graph.** `graph` turns raw edges into real links: include trees,
   exec and keybind to script chains, and shared color/font/path/variable
   references. Bare commands resolve against the project's command files by
   basename. Each file gets a role (config, bar, theme, script, and so on).
   For code languages, Go resolves in-module package imports to every file of the
   imported package (read from `go.mod`), TypeScript/JavaScript resolve relative
   imports, first-party monorepo packages (a `@scope/pkg` / `pkg/subpath` import
   resolves to that package's source by the `src/` convention, mapping the
   `package.json` name to its directory; built `dist/` paths from `exports` are
   ignored so edges land on real source), and tsconfig path aliases (`@/x` ->
   `src/x`, read from each tsconfig.json/jsconfig.json `paths` and scoped to that
   config's directory), Rust resolves `mod` declarations and
   `crate::` imports to module files (single crate or Cargo workspace), Python
   resolves absolute imports, and PHP resolves a `use Ns\Class` import to the
   file that declares that class (matching the class's recorded namespace and
   basename, so a namespace that lives in an off-convention directory still
   resolves), Java and Kotlin resolve an `import` to the class file under any
   module's source root (Maven, Gradle, or Kotlin-Multiplatform layouts; Kotlin
   and Java resolve to each other, and a member or nested-type import folds to
   its enclosing class file), Dart resolves a `package:<name>/path` or
   relative import to a workspace package's `lib/` (the name read from each
   pubspec.yaml), and Elixir resolves an `alias`/`import`/`use` to the file
   declaring that module (the `defmodule` name, like C# namespaces), so the graph
   queries work across a Go module, a TS app or monorepo, a Rust crate, a Python
   package, a PHP project, a JVM project, a Dart/Flutter app, or an Elixir/Phoenix
   project. External and standard-library imports stay informational.
3. **Store.** Source symbols, graph edges, FTS5, and sqlite-vec chunk embeddings
   live in each worktree's managed SQLite index. It also retains usage and
   tool-output artifacts, so it is not wholly disposable. Blast-radius loads the
   resolved edge set once and walks it with an in-memory BFS. The separate global
   catalog stores registered identities, minimized observation events, scoped
   memory metadata, and derived note search projections.
4. **Answer.** The shell query commands (in `cli`) run a querier directly and
   print TOON or JSON; `mcp` exposes the same queries to coding agents as tools;
   `lsp` exposes the index to editors (definition, references, hover,
   document/workspace symbols, code lens, completion, and `doctor` diagnostics).
   All three carry `file:line` provenance and use the current worktree's managed
   index. Code queries incrementally freshen source before answering and record
   token savings behind `prowl status`. Bootstrap and MCP memory-only calls
   bypass source index migration, refresh, and model/helper startup; MCP opens
   code services lazily on the first actual source request.

Indexing is incremental: only files whose content hash changed are reparsed, and
graph resolution re-runs globally so the index stays correct as files move around.

## Managed state and canonical memory

The private brain home is `PROWL_BRAIN_HOME`, otherwise
`$XDG_DATA_HOME/prowl-agent/brain`, falling back to
`~/.local/share/prowl-agent/brain`. Managed directories/files use 0700/0600.

```text
<brain-home>/
  brain.db                                      # registry and scoped memory catalog/events
  indexes/<project-id>/<worktree-id>/index.db    # source, usage, retained outputs
  projects/<project-id>/settings/               # settings when no explicit .prowl exists
  projects/<project-id>/{knowledge,proposals}/   # optional reviewed layer
  notes/projects/<project-id>/worktrees/<worktree-id>/
    learned/                                   # owned automatic OKF observations
    project-overview.md                         # durable editable overview
```

Opaque IDs persist independently of paths and Git history. Linked worktrees share
a project ID but not worktree IDs, indexes, or locks; independent clones do not
merge. Validated same-filesystem moves and aliases preserve identity. Explicit
relocation handles identity-bound moves rather than merging paths.

Existing explicit/nested `.prowl` settings and reviewed bundles retain precedence.
Legacy migration snapshots committed WAL and preserves all retained tables,
output IDs/expiry, usage, settings, notes, and proposals; it does not silently
delete old data. Future schemas and conflicting destinations are refused.
Restart old Prowl servers/processes after upgrading before resuming work.

OKF Markdown is canonical. The global catalog/FTS/model-keyed vectors are memory
projections, not a replacement notebook. Durable overview updates own only their
generated block, preserving user annotations. Automatic notes expire and
consolidate; durable notes and accepted project policy do not enter that automatic
lifecycle. Obsidian binding is an explicit transfer of one canonical location,
never a vault scan or a second editable mirror.

Recall applies project/worktree/session/privacy predicates before rank and limit.
The default is the current worktree plus eligible explicitly shared reusable
observations. Named/all-project selection is explicit and never widens session
authority. Forget installs non-content replay barriers and purges automatic
content and descendants; edited files, legacy remnants, and busy-reader WAL
cleanup can remain pending and are reported. Backups, exports, snapshots, and
open reader memory are outside that erasure claim.

See [the brain guide](KNOWLEDGE.md) for controls, scope, migration, and privacy.



## Native external evidence boundary

CLI, MCP and embedded callers share typed application operations rather than
launching generated shell commands. Request boundaries resolve the host's
workspace and exact session, honor root overrides and apply current policy.
Native metadata, Git, research and browser work never opens source services;
only actual source requests or explicit remote semantic indexing do so.

Research stores raw and normalized representations with independent SHA-256
hashes and external-untrusted provenance. A request captures its in-process
ingress ticket before asynchronous work; clear, forget or policy changes can
reject publication without issuing a fresh ticket. Qualified refs locate
evidence but do not authorize access. Explicit stateless reads neither access
old caches nor require project identity.

The OMP capture bridge is a bounded local per-tool child, not a provider or
daemon. It begins before the host request and admits known `web_search` and URL
`read` result shapes only. Captured cwd/session/tool-call identity survives host
context changes; clear/switch/shutdown cancels pending work. Eval stdout, shell
output, browser sessions, prompts, auth headers and arbitrary files are not
automatic research inputs. Browser evidence uses explicit `prowl browser read`.

Remote Git verifies tree membership at a pinned commit even on cache hits.
Selected materialization does not imply complete semantic coverage. Local Git
evidence reads raw immutable objects with fixed safe operations and no network.
Browser reads use fresh isolated profiles and the shared actual-dial network
policy, never existing user sessions. Top-level rendered DOM, raw HTTP and
normalized Markdown are different representations, not interchangeable hashes.

Remote protocol/object primitives adapt MIT-licensed
[ExploreRepo](https://github.com/autowert66/explorerepo) code at the pinned revision
recorded in `NOTICE.md`. The notice remains authoritative for copied code and
upstream copyright; architecture references do not replace license notices.

Derived embedding/token caches share immutable weights but not owner/session
profiles. Reuse predicates do not authorize source access; policy must apply
before private inputs reach a model. Vector disk persistence is explicit and
encrypted; no new generative runtime or attention/KV cache is present.

## Native change review

The experimental `prowl review` command group is CLI-first and has no MCP
core tool. `internal/cli/review.go` contains only Cobra wiring and presentation;
`internal/review` owns the transport-independent Git capture, raw churn
accounting, deterministic planning, bounded unit assembly, persistence, and
report validation. Prowl neither invokes a model nor claims semantic correctness;
substantive review remains the host coding agent's responsibility. Mandatory
generated routing and the GitHub Action cutover remain disabled until the frozen
held-out gates pass.

Workspace planning is a verified transaction. It fingerprints the resolved
`HEAD` plus tracked and untracked content around index refreshes, and accepts a
plan only when both captures and the published index signature agree; one full
retry is allowed before the operation fails as concurrently modified. Commit
and range scopes resolve immutable Git object IDs. When the checked-out
workspace is not exactly the clean resolved head, Prowl materializes a private
snapshot directly from Git tree/blob objects and builds a private head index
without checking out the revision or running repository code.

Plans and their private snapshots live outside the worktree under
`<git-common-dir>/prowl/`, so linked worktrees share one durable identity,
locking, collision, and retention domain without adding review artifacts to
workspace status. A plan ID binds the resolved scope, canonical patch, planning
outputs, and head-index content signature. Persisted manifests, snapshots,
mandatory unit payloads, and content-derived IDs are integrity-checked when
saved and loaded.

`review unit` reads one persisted territory at a time. Its complete owned patch
is mandatory; cited symbols and graph context are optional and bounded.
`review check` binds canonical `review.report.v1` JSON back to the plan,
recomputes workspace scope fingerprints and `HEAD` freshness, and validates
identity, locations, citations, recommendations, and structured receipt
coverage. Missing coverage is incomplete and a moved workspace is stale; both
fail closed. Commit and range plans remain bound to their immutable object IDs.
The checker validates deterministic evidence and coverage, not whether a
finding is semantically true.

`internal/revieweval` is a separate developer evaluation boundary rather than a
runtime review dependency. Corpus preparation binds candidates to immutable
source manifests, provenance and license records, Git revisions and exact
change facts, claim/audit evidence, partition membership, and frozen protocol
pins. Missing, ambiguous, or mismatched evidence fails preparation instead of
entering a tuning or held-out corpus.

Evaluation collection and scoring are separate phases. Collection retains
condition-neutral trial output and raw artifacts under the frozen toolchain and
budgets. Scoring later consumes that retained collection plus a frozen blind
adjudication matrix, applies deterministic failure scoring and aggregation, and
evaluates the shipping gates. This keeps corpus qualification, trial execution,
human evidence adjudication, and metric calculation as distinct boundaries.

## Semantic layer

Semantic search uses the bundled embedder by default and needs no model setup.
`embed` runs the code-trained static model2vec `potion-code-16M` shipped inside the
binary: it tokenizes with WordPiece, looks up a vector per token, takes a
weighted mean, and normalizes -- no neural runtime, no daemon, no download. Those
vectors live in `sqlite-vec` and power `similar_code` (vector nearest-neighbor
fused with full-text search by reciprocal rank fusion). `smart_search` adds a
query rewrite and a re-rank on top.

`assist` is an explicit opt-in for generation, query rewriting, and reranking.
An installed Ollama service or agent CLI is never selected merely because it
exists. Automatic discovery uses the static backend; optional `init` setup also
defaults to static. `--ai-provider ollama` or `--ai-provider agent` selects a helper
deliberately. Source embeddings remain
bundled Potion Code. A missing or failing helper preserves deterministic
retrieval; an unavailable embedder leaves lexical and structural search.

Optional static companion models can serve the knowledge-retrieval role without
a daemon. Installation requires license approval and pinned content verification.
Automatic knowledge needs neither `init` nor `knowledge init`: normal navigation
learns private scoped observations lazily. Reviewed OKF policy is a separate opt-in.
See [knowledge](KNOWLEDGE.md) and [agent intelligence](AGENT_INTELLIGENCE.md).

## Development

Run the test suite (cgo and the FTS5 tag are required):

```sh
CGO_ENABLED=1 go test -tags sqlite_fts5 ./...
```

Commit hooks live in `.githooks/`. Enable them with:

```sh
git config core.hooksPath .githooks
```
