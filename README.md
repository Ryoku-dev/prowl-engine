# Prowl Engine

Local code intelligence, indexing, and cited context for coding agents and editors,
with a private automatic global brain for observations and durable notes.

Prowl incrementally indexes source files into per-worktree managed SQLite indexes
with FTS5 and sqlite-vec. The bundled `potion-code-16M` model provides semantic
search in-process without credentials, downloads, a neural runtime, or a service.

## Build

```sh
git clone https://github.com/neur0map/prowl-engine.git
cd prowl-engine
CGO_ENABLED=1 go build -tags sqlite_fts5 -o prowl ./cmd/prowl
```

Go and a C compiler are required. Use the Go version in `go.mod`.

## Use

```sh
cd /path/to/project
prowl git status
prowl agent boot
prowl overview
prowl search "how is authentication validated"
prowl find ValidateToken
prowl def ValidateToken
prowl references ValidateToken
prowl outline internal/auth/service.go
prowl impact internal/auth/service.go
prowl peek internal/auth/service.go:40-90
prowl context search "authentication flow"
prowl brain status
prowl brain recall "authentication"
prowl learn recall "authentication"
prowl traverse internal/auth/service.go --depth 2
prowl orient
prowl changed
prowl wip
prowl doctor
```

Recognized Git repositories, linked worktrees, and supported manifest projects
work without `prowl init` or a project-local `.prowl` source cache. The first code
query indexes the current project; subsequent code queries refresh changed files.
Bootstrap and memory-only requests do not index source or load a model.
Results carry file and line citations. TOON is the default agent-facing output;
use `--json` for parsing scripts, or `--format human` / `--format markdown`.
Bare `prowl` prints command help.

Additional tools include scoped automatic observations, recoverable
tool-output artifacts, documentation indexing, reviewed knowledge proposals,
Git-aware review plans, typed dependency traversal, structural communities,
UI sketches, and symbol history. Native evidence workflows add pinned remote
repository exploration, historical Git source recovery, explicit HTTP/provider
research, and isolated browser inspection. Discover only the relevant workflow:

```sh
prowl capabilities search "remote repository"
prowl capabilities get explore-repository
prowl explore open https://github.com/neur0map/prowl-engine.git --ref refs/heads/main
prowl git search --ref HEAD --path internal --pattern cancellation
prowl web fetch https://example.org --no-retain
prowl browser capabilities
```

Git inspection, web, research and browser requests do not index project source
or load a model. `explore index` explicitly loads Potion Code for a temporary
remote index. Network and providers are explicit; browser actions and private-network
access are separate opt-ins. Permitted temporary research is captured locally
without init or manual save; snippets and rendered pages remain untrusted.
Keep immutable commits, hashes and incomplete coverage with results. Remote
search downloads whole blobs; selected indexing is not a complete graph.

`prowl serve` provides MCP over stdio; `--mcp-surface research` selects the small
optional native evidence surface, while core discovery stays lean.
`prowl lsp` provides editor navigation. See [agent intelligence](docs/AGENT_INTELLIGENCE.md),
[Git evidence](docs/GIT.md) and [context](docs/CONTEXT.md) for scope and recovery.

See [agent intelligence](docs/AGENT_INTELLIGENCE.md) for complete-response
budgets, automatic memory, native OMP/Claude hooks, and optional static companion
models. External generation/reranking helpers are explicit opt-ins; finding an
installed agent does not invoke it. No gateway or background service is required.

The global brain retains minimized observations locally, consolidates useful
evidence, and applies feedback, freshness, expiry, and retirement. This is
self-improving observational retrieval, not model-weight training, autonomous
source editing, or accepted policy generation. Cross-project sharing is off by
default; `PROWL_LEARNING=off` opts out of automatic learning.

See [the global brain and knowledge guide](docs/KNOWLEDGE.md) for stable
project/worktree identities, explicit cross-project scope, canonical editable OKF
Markdown, optional Obsidian binding, privacy controls, and honest deletion limits.
`prowl init` remains optional explicit setup; `prowl knowledge init` only creates
an optional reviewed OKF bundle. Neither is a memory prerequisite.

For agent Git workflows, [Git controls](docs/GIT.md) covers bounded status,
exact staged-candidate preflights, host-declared task paths, and explicit
publication gates. These commands need no source index and never mutate Git.
Agent-facing output stays TOON by default; use `--json` for JSON-parsing scripts.

## Recovered intelligence work

`consolidation/` retains additional implementations and language-analysis fixes
recovered from Hyakki, Rashin, and legacy embedded Prowl. The active engine now
includes the recovered parser/module-resolution, canonical source-snapshot,
Unicode normalization, embedded refresh/watch, citation-proof, and rollback
improvements. Other variants remain reference sources; model files and upstream
license notices are retained.

## Development

```sh
CGO_ENABLED=1 go build -tags sqlite_fts5 ./cmd/prowl
CGO_ENABLED=1 go test -tags sqlite_fts5 ./internal/parse/... ./internal/query/...
```

See [CONTRIBUTING.md](CONTRIBUTING.md), [architecture](docs/ARCHITECTURE.md),
and the context, knowledge, and review guides under `docs/`.

## License

MIT. See [LICENSE](LICENSE) and [NOTICE.md](NOTICE.md). Original upstream
copyright and third-party licenses remain intact.
