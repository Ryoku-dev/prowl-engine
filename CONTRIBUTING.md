# Contributing

Keep code intelligence local-first and preserve cited CLI, MCP, and LSP contracts.
Structural indexing must work without external credentials or a daemon.

## Checks

Go, a C compiler, and SQLite FTS5 are required. Plain `go test` without the tag
is not a valid check for this project.

```sh
CGO_ENABLED=1 go build -tags sqlite_fts5 ./cmd/prowl
CGO_ENABLED=1 go test -tags sqlite_fts5 ./internal/parse/... ./internal/query/...
CGO_ENABLED=1 go vet -tags sqlite_fts5 ./internal/cli ./cmd/prowl
```

Run tests for the packages changed and their callers. Recovered implementations
under consolidation are reference material, not additional root-module packages.
Preserve upstream copyright and licenses. Do not add authorship or co-author
trailers to commits. Keep integration writes bounded to Prowl-owned content.
