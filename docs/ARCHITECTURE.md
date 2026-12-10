# Architecture

Prowl is a local code-intelligence binary. It indexes projects into per-folder
SQLite and answers from that index through shell commands, an MCP stdio server,
and an LSP stdio server. Queries run in-process; no daemon is required.
Bare invocation prints the command reference.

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
internal/workspace   .prowl/ workspace, global registry, gitignore wiring
internal/embed       in-process static embedder: bundled model2vec model + WordPiece tokenizer (semantic search, no setup)
internal/assist      explicitly configured optional generation / rewrite / rerank helper; never replaces bundled source embeddings
internal/learning    automatic private scoped observations, freshness, feedback, expiry, and handoffs
internal/knowledge   canonical OKF Markdown and optional reviewed-policy proposals
internal/context     hybrid recall, pinned evidence, shared batches, and complete-response budgets
internal/artifact    scoped retained output and exact bounded recovery
internal/traverse    bounded typed relationships and structural community orientation
internal/companion   pinned optional static models, license gates, and local evaluation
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
3. **Store.** Everything lands in SQLite with an FTS5 full-text index and chunk
   embeddings in sqlite-vec. Blast-radius loads the
   resolved edge set once and walks it with an in-memory BFS.
4. **Answer.** The shell query commands (in `cli`) run a querier directly and
   print TOON or JSON; `mcp` exposes the same queries to coding agents as tools;
   `lsp` exposes the index to editors (definition, references, hover,
   document/workspace symbols, code lens, completion, and `doctor` diagnostics).
   All three carry `file:line` provenance and share the one `.prowl/index.db`.
   Each shell query and the MCP server freshen the index incrementally first, so
   answers are never stale; both also record the token savings behind
   `prowl status`.

Indexing is incremental: only files whose content hash changed are reparsed, and
graph resolution re-runs globally so the index stays correct as files move around.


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
exists. Normal `init` selects the static backend; `--ai-provider ollama` or
`--ai-provider agent` selects a helper deliberately. Source embeddings remain
bundled Potion Code. A missing or failing helper preserves deterministic
retrieval; an unavailable embedder leaves lexical and structural search.

Optional static companion models can serve the knowledge-retrieval role without
a daemon. Installation requires license approval and pinned content verification.
Automatic knowledge needs no `knowledge init`: normal navigation learns private
scoped observations lazily. Reviewed OKF policy remains a separate opt-in.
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
