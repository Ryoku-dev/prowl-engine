# Prowl Engine

Local code intelligence, indexing, and cited context for coding agents and editors.

Prowl incrementally indexes source files into SQLite with FTS5 and sqlite-vec.
The bundled `potion-code-16M` model provides semantic search in-process without
credentials, downloads, a neural runtime, or a background service.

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
prowl init --no-input
prowl overview
prowl search "how is authentication validated"
prowl find ValidateToken
prowl def ValidateToken
prowl references ValidateToken
prowl outline internal/auth/service.go
prowl impact internal/auth/service.go
prowl peek internal/auth/service.go:40-90
prowl context search "authentication flow"
prowl agent boot --json
prowl batch --requests '[{"question":"authentication flow"},{"question":"token expiry tests"}]' --json
prowl learn recall "authentication"
prowl traverse internal/auth/service.go --depth 2
prowl orient
prowl changed
prowl wip
prowl doctor
```

Queries refresh changed files before answering. Results carry file and line
citations. TOON is the default output; use `--json`, `--format human`, or
`--format markdown` when needed. Bare `prowl` prints command help.

Additional tools include searchable automatic project observations, recoverable
tool-output artifacts, documentation indexing, reviewed knowledge proposals,
Git-aware review plans, typed dependency traversal, structural communities,
UI sketches, and symbol history. `prowl serve` provides MCP over stdio, and
`prowl lsp` provides editor navigation.

See [agent intelligence](docs/AGENT_INTELLIGENCE.md) for complete-response
budgets, automatic memory, native OMP/Claude hooks, and optional static companion
models. External generation/reranking helpers are explicit opt-ins; finding an
installed agent does not invoke it. No gateway or background service is required.

Knowledge learning starts automatically after normal workspace setup; there is
no separate memory initialization. `prowl knowledge init` is only for an optional
reviewed OKF bundle. See [knowledge](docs/KNOWLEDGE.md) for the distinction.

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
