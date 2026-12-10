# Prowl Agent — Indexed Core (M1) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Ship Prowl Agent M1 — a local-first ricing/dotfiles config-intelligence backend: per-folder SQLite index (graph + FTS5), Tree-sitter extraction for the M1 language set, hash-based incremental indexing, 12 structural MCP queries, and an `init` wizard / `status` CLI — with dormant hooks for the M2 AI-assist layer.

**Architecture:** A cgo Go binary. `internal/store` (SQLite/FTS5) holds files/symbols/resources/edges/chunks. `internal/parse` loads `go-sitter-forest` grammars behind an `Extractor` interface; `internal/graph` runs include/exec/resource resolution passes; `internal/index` walks + hashes + orchestrates incrementally; `internal/query` answers the 12 ops; `internal/mcp` exposes them over stdio via the official MCP SDK; `internal/cli` is the `huh` wizard + `status`.

**Tech Stack:** Go 1.26 (cgo, Linux-only) · `mattn/go-sqlite3` (`sqlite_fts5`) · `alexaandru/go-tree-sitter-bare` + `go-sitter-forest/*` · `modelcontextprotocol/go-sdk` v1.6.1 · `charm.land/huh/v2` + `spf13/cobra` · `BurntSushi/toml` · `cespare/xxhash/v2`. M2-only: `asg017/sqlite-vec-go-bindings/cgo` + Ollama HTTP.

**Spec:** `docs/superpowers/specs/2026-06-09-prowl-agent-indexed-core-design.md`

---

## Conventions

- **Module path:** `github.com/prowl-agent/prowl-agent` (placeholder; rename before publish).
- **Build/test tags:** cgo on; SQLite needs `-tags sqlite_fts5`. All commands below include it. Set `CGO_ENABLED=1`.
- **TDD:** write the failing test, run it red, implement minimally, run it green, commit. One logical step per commit.
- **No mocks for SQLite:** tests open a real DB in `t.TempDir()`.
- **Fixtures:** mini-rices under `testdata/`.

## File structure (created across phases)

```
go.mod / go.sum
.gitignore
cmd/prowl-agent/main.go            # cobra root, version, wires subcommands
internal/config/config.go         # config.toml + rules.toml structs, load/save, defaults
internal/workspace/workspace.go   # .prowl/ creation, resolve-up, gitignore append
internal/workspace/registry.go    # XDG global registry read/write
internal/store/schema.sql         # embedded DDL
internal/store/store.go           # Open, migrate, tx helpers
internal/store/files.go           # files CRUD
internal/store/graph.go           # symbols/resources/edges/chunks writes + FTS sync
internal/store/queries.go         # read queries incl. recursive CTEs
internal/parse/detect.go          # language detection
internal/parse/parser.go          # grammar registry + Parse()
internal/parse/extract/extract.go # Extractor interface + result types
internal/parse/extract/lua.go     # + bash.go python.go css.go hyprlang.go qml.go structured.go generic.go
internal/parse/extract/queries/*.scm
internal/graph/resolve.go         # include/exec/resource resolution passes
internal/graph/role.go            # file role inference
internal/index/walk.go            # ignore-aware walker
internal/index/index.go           # incremental orchestration
internal/query/query.go           # the 12 ops over *store.Store
internal/mcp/server.go            # tool structs + handlers + serve
internal/assist/assist.go         # Inferencer interface + Ollama client (M1 stubs)
internal/cli/init.go status.go inject.go
testdata/rice-hypr/ ...           # fixtures
```

---

## Phase A — Scaffold & cgo toolchain proof

### Task A1: Module + root command

**Files:** Create `go.mod`, `.gitignore`, `cmd/prowl-agent/main.go`.

- [ ] **Step 1: init module**

```bash
cd ~/Work/prowl-agent
go mod init github.com/prowl-agent/prowl-agent
printf '/prowl-agent\n/dist/\n*.db\n*.db-*\n.prowl/\n' > .gitignore
```

- [ ] **Step 2: root command**

`cmd/prowl-agent/main.go`:
```go
package main

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"
)

var version = "0.1.0-dev"

func main() {
	root := &cobra.Command{
		Use:           "prowl-agent",
		Short:         "Local-first ricing/dotfiles config-intelligence backend",
		SilenceUsage:  true,
		SilenceErrors: true,
		Version:       version,
	}
	// subcommands wired in later tasks: newInitCmd(), newStatusCmd(), newServeCmd()
	if err := root.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}
```

- [ ] **Step 3: build**

Run: `CGO_ENABLED=1 go build -tags sqlite_fts5 ./...`
Expected: builds; `go run . --version` prints `prowl-agent version 0.1.0-dev`.

- [ ] **Step 4: commit** — `git add -A && git commit -m "feat: scaffold module and root command"`

### Task A2: cgo stack smoke test

**Files:** Test `internal/store/smoke_test.go` (temporary; proves the riskiest deps link together).

- [ ] **Step 1: failing test**

```go
package store

import (
	"context"
	"database/sql"
	"testing"

	sitter "github.com/alexaandru/go-tree-sitter-bare"
	"github.com/alexaandru/go-sitter-forest/lua"
	_ "github.com/mattn/go-sqlite3"
)

func TestCgoStack(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil { t.Fatal(err) }
	defer db.Close()
	if _, err := db.Exec(`CREATE VIRTUAL TABLE f USING fts5(x)`); err != nil {
		t.Fatalf("fts5 unavailable (need -tags sqlite_fts5): %v", err)
	}
	p := sitter.NewParser()
	if ok := p.SetLanguage(sitter.NewLanguage(lua.GetLanguage())); !ok {
		t.Fatal("set lua language failed")
	}
	tree, err := p.ParseString(context.Background(), nil, []byte("local x = 1"))
	if err != nil { t.Fatal(err) }
	defer tree.Close()
	if got := tree.RootNode().Type(); got != "chunk" {
		t.Fatalf("root type = %q, want chunk", got)
	}
}
```

- [ ] **Step 2: get deps + run**

```bash
go get github.com/mattn/go-sqlite3 github.com/alexaandru/go-tree-sitter-bare github.com/alexaandru/go-sitter-forest/lua
CGO_ENABLED=1 go test -tags sqlite_fts5 ./internal/store/ -run TestCgoStack -v
```
Expected: PASS. If FTS5 error → confirm `-tags sqlite_fts5`. (First build is slow; cgo compiles SQLite + grammar.)

- [ ] **Step 3: commit** — `git commit -am "test: prove cgo sqlite+fts5+tree-sitter stack links"`

> Gate: do not proceed past A2 until it is green. This de-risks the entire build.

---

## Phase B — Store layer

### Task B1: schema + Open/migrate

**Files:** `internal/store/schema.sql`, `internal/store/store.go`, test `internal/store/store_test.go`.

- [ ] **Step 1: schema.sql** — exact DDL from spec §5 (files, symbols, resources, edges, chunks, fts_chunks, fts_symbols external-content, meta) plus the indexes and FTS sync triggers:

```sql
PRAGMA foreign_keys = ON;
CREATE TABLE IF NOT EXISTS files ( ... );        -- per spec §5
CREATE TABLE IF NOT EXISTS symbols ( ... );
CREATE TABLE IF NOT EXISTS resources ( ... );
CREATE TABLE IF NOT EXISTS edges ( ... );
CREATE TABLE IF NOT EXISTS chunks ( ... );
CREATE VIRTUAL TABLE IF NOT EXISTS fts_chunks USING fts5(text, content='chunks', content_rowid='id');
CREATE VIRTUAL TABLE IF NOT EXISTS fts_symbols USING fts5(name, signature, content='symbols', content_rowid='id');
-- triggers to keep external-content FTS in sync on insert/delete of chunks & symbols
CREATE TRIGGER IF NOT EXISTS chunks_ai AFTER INSERT ON chunks BEGIN
  INSERT INTO fts_chunks(rowid, text) VALUES (new.id, new.text); END;
CREATE TRIGGER IF NOT EXISTS chunks_ad AFTER DELETE ON chunks BEGIN
  INSERT INTO fts_chunks(fts_chunks, rowid, text) VALUES ('delete', old.id, old.text); END;
-- analogous symbols_ai / symbols_ad
CREATE TABLE IF NOT EXISTS meta (key TEXT PRIMARY KEY, value TEXT);
-- indexes per spec §5
```

- [ ] **Step 2: store.go**

```go
package store

import (
	"database/sql"
	_ "embed"
	_ "github.com/mattn/go-sqlite3"
)

//go:embed schema.sql
var schemaSQL string

const schemaVersion = 1

type Store struct{ db *sql.DB }

func Open(path string) (*Store, error) {
	db, err := sql.Open("sqlite3", "file:"+path+"?_journal_mode=WAL&_foreign_keys=on&_busy_timeout=5000")
	if err != nil { return nil, err }
	if _, err := db.Exec(schemaSQL); err != nil { db.Close(); return nil, err }
	if _, err := db.Exec(`INSERT OR IGNORE INTO meta(key,value) VALUES('schema_version',?)`, schemaVersion); err != nil {
		db.Close(); return nil, err
	}
	return &Store{db: db}, nil
}
func (s *Store) Close() error { return s.db.Close() }
```

- [ ] **Step 3: test** — `Open(filepath.Join(t.TempDir(),"i.db"))` succeeds; `schema_version` row == 1; re-`Open` (idempotent) succeeds.
- [ ] **Step 4: run** `CGO_ENABLED=1 go test -tags sqlite_fts5 ./internal/store/ -v` → PASS.
- [ ] **Step 5: commit** — `feat(store): schema, WAL open, migration`

### Task B2: files CRUD

**Files:** `internal/store/files.go`, test `files_test.go`.

- [ ] Test first: `UpsertFile(File{RelPath:"a.lua",Lang:"lua",Hash:"h1",...})` returns id; `GetFileByPath("a.lua")` round-trips; second upsert with new hash updates in place (same id); `DeleteFileByPath("a.lua")` removes it.
- [ ] Implement `type File struct{...}` (mirrors files columns), `UpsertFile`, `GetFileByPath`, `DeleteFileByPath`, `AllFiles`. Use `INSERT ... ON CONFLICT(rel_path) DO UPDATE`.
- [ ] Run → PASS. Commit `feat(store): files CRUD`.

### Task B3: graph writes + FTS

**Files:** `internal/store/graph.go`, test `graph_test.go`.

- [ ] Test first: insert a file; `InsertSymbol`, `InsertResource`, `InsertEdge`, `InsertChunk`; `SearchSymbols("foo")` (FTS) and `SearchChunks("bar")` return inserted rows; deleting the file cascades (symbols/chunks gone, FTS rows gone via triggers).
- [ ] Implement insert helpers (batched within a tx) + `ReplaceFileGraph(fileID, Result)` that deletes prior rows for the file then inserts new (used by incremental). Add `SearchSymbols`/`SearchChunks` using `MATCH`.
- [ ] Run → PASS. Commit `feat(store): symbol/resource/edge/chunk writes + FTS search`.

### Task B4: read queries (incl. recursive CTE)

**Files:** `internal/store/queries.go`, test `queries_test.go`.

- [ ] Test first: build a tiny graph (a→b→c includes edges); `IncomingEdges`/`OutgoingEdges` by node; `TransitiveDependents(fileID)` (recursive CTE over includes+references+execs) returns {b,a-ish} with depth; `DanglingEdges()` returns unresolved.
- [ ] Implement those readers + `NeighborsByKind`, `RootsReaching(fileID)` (for entrypoints), `FanIn()`/`SizeRank()` (hotspots). Recursive CTE example:

```sql
WITH RECURSIVE dep(id,depth) AS (
  SELECT ? ,0
  UNION
  SELECT e.src_id, dep.depth+1 FROM edges e JOIN dep
    ON e.dst_type='file' AND e.dst_id=dep.id
   WHERE e.kind IN ('includes','references','execs') AND e.src_type='file'
) SELECT id,min(depth) FROM dep WHERE id<>? GROUP BY id ORDER BY 2,1;
```

- [ ] Run → PASS. Commit `feat(store): graph read queries + blast-radius CTE`.

---

## Phase C — Parse layer

### Task C1: language detection

**Files:** `internal/parse/detect.go`, test `detect_test.go`.

- [ ] Test: `Detect("foo.lua","")`→"lua"; `.py`→"python"; `.sh`/shebang `#!/bin/bash`→"bash"; `.css`/`.scss`; `.qml`→"qml"; `hyprland.conf` (path contains `hypr/` and `.conf`)→"hyprlang"; `config` under `sway/`→"generic-sway"; unknown→"". 
- [ ] Implement extension map + shebang sniff + path-marker rules; return canonical lang id. Commit `feat(parse): language detection`.

### Task C2: grammar registry + Parse

**Files:** `internal/parse/parser.go`, test `parser_test.go`.

- [ ] Test: `Parse("lua", []byte("local x=1"))` returns a non-nil tree whose root type == "chunk"; `Parse("python", ...)`, `Parse("bash", ...)`, `Parse("css", ...)`, `Parse("hyprlang", ...)`, `Parse("qml", ...)` each parse a 1-liner without error; unknown lang → error.
- [ ] Implement a registry mapping lang id → `func() unsafe.Pointer` (the grammar `GetLanguage`), and `Parse(lang, src)`:

```go
import (
	sitter "github.com/alexaandru/go-tree-sitter-bare"
	"github.com/alexaandru/go-sitter-forest/lua"
	// python, bash, css, scss, json, yaml, toml, ini, hyprlang, qmljs
)
var grammars = map[string]func() unsafe.Pointer{
	"lua": lua.GetLanguage, "python": python.GetLanguage, /* ... */
}
func Parse(lang string, src []byte) (*sitter.Tree, error) {
	g, ok := grammars[lang]; if !ok { return nil, fmt.Errorf("no grammar: %s", lang) }
	p := sitter.NewParser()
	if !p.SetLanguage(sitter.NewLanguage(g())) { return nil, fmt.Errorf("set language: %s", lang) }
	return p.ParseString(context.Background(), nil, src)   // caller MUST tree.Close()
}
```

- [ ] `go get` each grammar module. Run → PASS. Commit `feat(parse): grammar registry + Parse`.

### Task C3: Extractor interface + result types

**Files:** `internal/parse/extract/extract.go`.

- [ ] Define (no test; pure types, exercised by C4+):

```go
package extract

type Symbol struct { Name, Kind, Signature string; StartLine, EndLine int; Parent string }
type Resource struct { Kind, Name, Value string; Line int }
// RawEdge: dst is an unresolved string (path/var/cmd); resolution fills it in later.
type RawEdge struct { SrcKind, SrcName, Kind, Raw string; Line int }
type Chunk struct { StartLine, EndLine int; Text string }
type Result struct { Symbols []Symbol; Resources []Resource; Edges []RawEdge; Chunks []Chunk }

type Extractor interface {
	Lang() string
	Extract(src []byte) (Result, error)   // owns parse+query+tree.Close internally
}
```

- [ ] Add a shared query helper `runQuery(lang string, src, scm []byte, fn func(captureName string, node ...))` that wraps `Parse` + `sitter.NewQuery`/`NewQueryCursor` + `qc.Matches` + per-capture callback using `q.CaptureNameForId(c.Index)`, and closes the tree. Commit `feat(extract): interface + result types + query helper`.

### Task C4: Lua extractor (template for C5–C11)

**Files:** `internal/parse/extract/lua.go`, `queries/lua.scm`, test `lua_test.go`, fixture `testdata/lua/init.lua`.

- [ ] **Test first** against a fixture containing `function M.setup()`, `local function helper()`, `require("foo.bar")`, `vim.keymap.set("n","<leader>x", ...)`:
  - Symbols include `{Name:"M.setup",Kind:"function"}` and `{Name:"helper",Kind:"function"}`.
  - Edges include `{Kind:"includes",Raw:"foo.bar"}` (from `require`).
  - Chunks cover the file.
- [ ] **`queries/lua.scm`** (embed dir via `//go:embed queries/*.scm`):

```scm
(function_declaration name: (_) @func.name) @func.def
(function_call
  name: ((identifier) @_req (#eq? @_req "require"))
  arguments: (arguments (string content: (_) @require.path)))
```

- [ ] **Implement** `luaExtractor` using `runQuery`, mapping `func.name`→Symbol(function), `require.path`→RawEdge(includes). Chunk the file into ~40-line windows. Register in an `extractors` map keyed by lang.
- [ ] Run → PASS. Commit `feat(extract): lua extractor`.

### Tasks C5–C11: remaining extractors

Each follows C4's pattern (fixture → test asserting specific symbols/resources/edges → `.scm` query → implementation → register). Provide the **specific** capture set per language:

- [ ] **C5 bash.go** — `function_definition name:(word)@func` → Symbol(function); `command name:(command_name)@cmd` where cmd=="source"/"."→ RawEdge(includes, arg); other command invocations of script-like args (`*.sh`, paths) → RawEdge(execs). Fixture: a script with a function + `source ./lib.sh` + `~/.config/x/y.sh` call.
- [ ] **C6 python.go** — `function_definition`/`class_definition` name → Symbol; `import_statement`/`import_from_statement` → RawEdge(includes, module). Fixture: qtile-style config.
- [ ] **C7 css.go** (also scss) — declarations `--x: #hex` → Resource(color/var decl) + RawEdge(declares_resource); `var(--x)` → RawEdge(uses_resource); `@import "f"` → RawEdge(includes); hex literals → Resource(color). Fixture: waybar `style.css`.
- [ ] **C8 hyprlang.go** — top-level/section assignments → Symbol(setting) + Resource for `$var = val` (declares_resource) and color values; `source = path` → RawEdge(includes); `bind = MODS,KEY,exec,CMD` → Symbol(keybind) + RawEdge(binds, CMD); `exec`/`exec-once = CMD` → RawEdge(execs/autostarts, CMD); `$var` usages → RawEdge(uses_resource). Fixture: `hyprland.conf`.
- [ ] **C9 qml.go** (qmljs) — `ui_object_definition`/component + `id:` → Symbol(component/qml_id); `import` → RawEdge(includes). Fixture: a Quickshell bar `.qml`.
- [ ] **C10 structured.go** — TOML/YAML/JSON/INI: keys (dotted path) → Symbol(setting); string values that look like paths → RawEdge(references, path). One extractor parameterized by lang. Fixtures: `alacritty.toml`, `waybar/config` (json), `starship.toml`.
- [ ] **C11 generic.go** — line-oriented fallback (no grammar) for sway/i3/rofi/polybar/kitty/dunst: regex per line for `key value`/`key=value` → Symbol(setting); `include`/`source` → includes; `exec[_always] CMD`/`bindsym MODS KEY exec CMD` → execs/binds; `$var`/`@theme` → resources. Fixture: sway `config`, rofi `.rasi`.

Each: test → query/regex → impl → register → run → commit `feat(extract): <lang> extractor`.

---

## Phase D — Graph resolution

### Task D1: include resolution

**Files:** `internal/graph/resolve.go`, test `resolve_test.go`.

- [ ] Test: given files `{a.conf, theme/b.conf, scripts/x.sh}` and raw includes `{a.conf -> "theme/b.conf"}`, `{a.conf -> "~/.config/<root>/theme/b.conf"}`, resolution links them to the right `file_id` (`resolved=1`); an include to `"missing.conf"` stays `resolved=0`. Lua `require("foo.bar")` resolves to `foo/bar.lua` when present.
- [ ] Implement `ResolveIncludes(s *store.Store, root string)`: for each unresolved includes edge, normalize `raw` (expand `~`→home, join relative to including file dir, `require` dotted→slash+`.lua`), look up in files by rel_path; set dst + resolved. Commit `feat(graph): include resolution`.

### Task D2: exec/keybind resolution

- [ ] Test: raw `binds`/`execs` edges whose `raw` command strings contain a script path resolve to the script file; bare binaries (`firefox`) mark external (`resolved=0`, kept with raw). Keybind symbol links to resolved target.
- [ ] Implement `ResolveExec`: tokenize command (shell-split first token + scan for path-like args), expand `~`, resolve against files. Commit `feat(graph): exec/keybind resolution`.

### Task D3: resource resolution

- [ ] Test: `uses_resource raw="--accent"` links to the `declares_resource` of `--accent`; a hardcoded `#1e1e2e` equal to a declared palette value yields an `architecture` candidate edge/flag.
- [ ] Implement `ResolveResources`: build name→declaration map, link usages; flag literal-equals-declared. Commit `feat(graph): resource resolution`.

### Task D4: role inference

- [ ] Test: `hypr/hyprland.conf`→"wm-config"; `waybar/*`→"bar"; `scripts/*.sh`→"script"; `*.qml`→"widget"; `kitty.conf`→"terminal"; `gtk.css`/themes→"theme".
- [ ] Implement `InferRole(relPath, lang) string` (path-marker + lang table). Commit `feat(graph): role inference`.

---

## Phase E — Index orchestration

### Task E1: ignore-aware walker

**Files:** `internal/index/walk.go`, test `walk_test.go`.

- [ ] Test: a temp tree with `.prowl/`, a `.gitignore` excluding `ignored/`, and a config glob `*.log` → `Walk` yields only the expected files, never `.prowl/` or ignored entries.
- [ ] Implement `Walk(root string, ignore []string) ([]string, error)` using `filepath.WalkDir` + a gitignore matcher (parse `.gitignore` lines; simple glob match is sufficient for M1) + always-skip `.prowl/` and `.git/`. Commit `feat(index): ignore-aware walker`.

### Task E2: incremental indexer

**Files:** `internal/index/index.go`, test `index_test.go`.

- [ ] Test (the key incremental guarantee): index a fixture rice → assert file/symbol/edge counts. Touch one file's content, re-`Index` → assert only that file was reparsed (spy via a parse counter or mtime/hash check) and the graph updated; delete a file → its rows gone; resolution edges recomputed.
- [ ] Implement `Index(s, root, cfg)`: Walk → for each file xxhash; compare to stored; parse+extract changed via `extract` registry; `ReplaceFileGraph`; delete missing; then run D1–D4 resolution; update `meta.last_full_index`. Return a summary struct (counts, dirty). Commit `feat(index): incremental indexing pipeline`.

---

## Phase F — Query layer

**Files:** `internal/query/query.go`, tests `query_test.go` (shared fixture indexed once via E2). Each op: typed result struct + function on `*Querier{store}`; deterministic ordering; bounded `limit`.

- [ ] **F1** `FindSymbol(name)`, `FindReferences(symID)`, `FindCallers(symID)`, `FindCallees(symID)` — test against fixture; assert exact rows + stable order. Commit.
- [ ] **F2** `FileRelations(path)`, `BlastRadius(pathOrSym)` (uses CTE), `EntrypointsFor(path)` — test transitive correctness. Commit.
- [ ] **F3** `TestsFor(pathOrSym)` (best-effort + `Limited bool`), `SimilarCode(query)` (FTS-ranked in M1). Commit.
- [ ] **F4** `ArchitectureViolations()` (dangling refs + orphan scripts + literal-where-var), `RepoHotspots()` (fan-in/size/most-referenced), `Status()` (counts/freshness/coverage/ai). Commit.

Each result type is JSON-tagged and compact, every item carries `File string; Line int` provenance.

---

## Phase G — MCP server

### Task G1: tools + serve

**Files:** `internal/mcp/server.go`, `cmd/prowl-agent` wires `newServeCmd`.

- [ ] Implement input/output structs per tool (jsonschema tags) and handlers that resolve `.prowl/` from cwd, open the store, ensure-fresh (background incremental), call the matching `query` op, return the typed Out. Register with `mcp.AddTool`. Example:

```go
type FindSymbolIn struct { Name string `json:"name" jsonschema:"symbol name to find"` }
type FindSymbolOut struct { Symbols []query.SymbolHit `json:"symbols"` }
func (h *Handlers) findSymbol(ctx context.Context, _ *mcp.CallToolRequest, in FindSymbolIn) (*mcp.CallToolResult, FindSymbolOut, error) {
	hits, err := h.q.FindSymbol(in.Name); if err != nil { return nil, FindSymbolOut{}, err }
	return nil, FindSymbolOut{Symbols: hits}, nil
}
// in Serve(): s := mcp.NewServer(&mcp.Implementation{Name:"prowl-agent",Version:version}, nil)
// mcp.AddTool(s, &mcp.Tool{Name:"find_symbol", Description:"..."}, h.findSymbol) ... for all 12 + reindex
// return s.Run(ctx, &mcp.StdioTransport{})
```

- [ ] Add `reindex` tool and resources (`prowl://status`,`prowl://rules`,`prowl://file/{path}`). Build. Commit `feat(mcp): stdio server exposing 12 query tools`.

### Task G2: MCP integration test

**Files:** `internal/mcp/server_test.go`.

- [ ] Test: index a fixture into a temp `.prowl`, start the server in-process, connect an `mcp.Client` over an in-memory transport (or `CommandTransport` to a built binary), `initialize` → `CallTool("find_symbol",{name:...})` → assert JSON output matches the known fixture symbol. Run → PASS. Commit `test(mcp): stdio initialize + tools/call integration`.

---

## Phase H — Workspace & config

- [ ] **H1 config** `internal/config/config.go` — `Config` + `Rules` structs (TOML), `Load(dir)`/`Save(dir)`, `Default()` (ignore globs, languages, `[ai] enabled=false`, default model names, ollama url). Test round-trip + defaults. Commit.
- [ ] **H2 workspace** `internal/workspace/workspace.go` — `Create(root)` makes `.prowl/{config.toml,rules.toml,logs}` + opens `index.db`; `Resolve(cwd)` walks up to find `.prowl`. `registry.go` — `Register(root, ai)`, `List()` at `$XDG_STATE_HOME/prowl-agent/registry.json`. Tests. Commit.
- [ ] **H3 gitignore** — `EnsureIgnored(root, ".prowl/")` appends if missing, creates file if absent, idempotent. Test. Commit.

---

## Phase I — CLI

### Task I1: init wizard

**Files:** `internal/cli/init.go`.

- [ ] Implement `RunInit(opts)` (testable core, separate from the huh UI):
  1. resolve/confirm root; 2. detect profile (markers); 3. AI choice (opts or wizard); 4. `workspace.Create`; 5. write config (ai enabled per choice); 6. `index.Index`; 7. `inject` (.mcp.json + AGENTS.md); 8. `EnsureIgnored`; 9. `registry.Register`.
- [ ] huh UI in `newInitCmd`: a `huh.NewForm` with a profile confirm, a `huh.NewConfirm().Title("Enable AI-assisted semantic search?")` (explain benefits in `Description`), model-tier `huh.NewSelect[string]`. On `--no-ai`/`--yes`, skip the form and call `RunInit` directly.
- [ ] Test `RunInit` with `{AI:false, Yes:true}` on a fixture: creates `.prowl`, index populated, `.mcp.json` + `AGENTS.md` written, `.gitignore` updated, registry has the root. Commit `feat(cli): init wizard + non-interactive core`.

### Task I2: status

- [ ] `newStatusCmd`: no `.prowl` in cwd → print registry list; inside a project → counts/freshness/languages/ai from store + `meta`. `--json` emits the struct. Test the formatting functions on a seeded store. Commit `feat(cli): status command`.

### Task I3: agent injection

**Files:** `internal/cli/inject.go`.

- [ ] `Inject(root)`: write `.mcp.json` registering `{command:"prowl-agent", args:["serve"]}`; write/patch `AGENTS.md` with the "query Prowl Agent first" instructions block (idempotent marker). Test files' content. Commit `feat(cli): MCP config + agent instruction injection`.

---

## Phase J — AI hooks (M1 seams only)

- [ ] **J1** `internal/assist/assist.go` — `type Inferencer interface { Embed(ctx, []string)([][]float32,error); Generate(ctx,prompt string)(string,error); Rerank(ctx,query string,docs []string)([]int,error) }` and an `OllamaClient` struct implementing it via HTTP (`/api/embed`,`/api/generate`). **Not** wired into queries in M1. Unit test the request/response marshaling against a stub `httptest.Server`. Commit `feat(assist): Inferencer interface + Ollama client (M2 wiring deferred)`.
- [ ] **J2** store: `EnableVectors(dim)` creates `vec_chunks`/`embeddings_meta` lazily (guarded; only called when `config.ai.enabled`). M1 default leaves them absent. Test that Open works without them and `EnableVectors` is idempotent (skip the actual `vec0` until M2 to avoid the sqlite-vec dep in M1 — stub with a plain table + TODO marker referencing M2 task). Commit.

---

## Phase K — Verification (final)

- [ ] Build: `CGO_ENABLED=1 go build -tags sqlite_fts5 ./...` → clean.
- [ ] Test: `CGO_ENABLED=1 go test -tags sqlite_fts5 ./...` → all green.
- [ ] Vet/format: `gofmt -l .` (empty) and `go vet -tags sqlite_fts5 ./...`.
- [ ] Dogfood: `go run -tags sqlite_fts5 . init --no-ai --yes` in `testdata/rice-hypr/`; then run the built binary as an MCP server and `find_symbol`/`blast_radius` a known fixture symbol; confirm cited results.
- [ ] Update `CHANGELOG.md` / `README.md` (usage, cgo prereqs) — **only after the above pass.**

---

## Self-review notes

- Spec coverage: CLI (I1–I3,G1), workspace/registry/auto-ignore (H1–H3), schema+FTS+dormant-vec (B1,J2), all M1 grammars (C4–C11), three resolution passes (D1–D3), incremental (E2), 12 queries (F1–F4), MCP stdio (G1–G2), AI hooks (J1–J2), determinism+tests (every task), dependencies (Conventions). 
- The only intentional deferral inside M1: `vec0` real table creation is stubbed in J2 to avoid pulling the sqlite-vec dep before M2 (the interface + lazy-create seam exists). All other M1 items are fully implemented.
```
