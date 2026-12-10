# Contributing

Keep code intelligence local-first and preserve cited CLI, MCP, and LSP contracts.
Structural indexing must work without external credentials or a daemon.

Keep automatic project discovery separate from source indexing. Bootstrap,
catalog, and memory-only requests must not index source, load models, invoke
helpers, or write project-local setup. Code requests lazily refresh the current
worktree's managed index. Preserve existing explicit settings and reviewed policy.

Use stable project/worktree identities and qualified memory/output references;
never derive global authorization from paths, remote URLs, or bare note IDs.
Apply owner, session, and privacy predicates before ranking and limits.
Canonical OKF Markdown is authoritative; automatic observations are not accepted
policy. Preserve human edits, replay barriers, retained outputs, usage, and legacy
state during migration. See [knowledge](docs/KNOWLEDGE.md).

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
Tests that open managed state must isolate `HOME`, `PROWL_BRAIN_HOME`, and legacy
XDG state/config paths in temporary directories. Never use a contributor's real
catalog, notes, vault, integrations, credentials, or network/model helpers.
Preserve upstream copyright and licenses. Do not add authorship or co-author
trailers to commits. Keep integration writes bounded to Prowl-owned content.
