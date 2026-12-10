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
prowl changed
prowl wip
prowl doctor
```

Queries refresh changed files before answering. Results carry file and line
citations. TOON is the default output; use `--json`, `--format human`, or
`--format markdown` when needed. Bare `prowl` prints command help.

Additional tools include documentation indexing, project knowledge proposals,
Git-aware review plans and bounded review units, dependency graphs, UI sketches,
symbol history, and token-savings estimates. `prowl serve` provides MCP over
stdio, and `prowl lsp` provides editor navigation. `prowl init` and `prowl skills`
configure code-intelligence integrations through owned, previewable writes.

Structural and lexical indexing work independently of optional local semantic
helpers. The built-in model remains available without Ollama or another helper.

## Recovered intelligence work

`consolidation/` retains additional source implementations and language-analysis
fixes recovered from Hyakki, Rashin, and legacy embedded Prowl. These are reference
sources, not silently merged into the root implementation. See its inventory
before adopting a fix. Model files and upstream license notices are retained.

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
