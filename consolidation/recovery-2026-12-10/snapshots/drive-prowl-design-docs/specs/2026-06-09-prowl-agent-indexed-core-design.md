# Prowl Agent — Indexed Core (M1) Design

**Date:** 2026-06-09
**Status:** Approved (brainstorming → spec)
**Author:** carlos
**Scope of this document:** Milestone 1 (Indexed Core) plus the forward-compatible hooks for Milestone 2 (AI-assist). Milestones 3–5 are named and bounded but specified later in their own docs.

---

## 1. Product summary

Prowl Agent is a **local-first ricing / dotfiles config-intelligence backend**. It indexes a Linux rice (window-manager configs, bars, widgets, themes, scripts) into a persistent, per-folder SQLite store that combines a structural code graph with full-text search, and exposes precise, relationship-aware queries to AI coding agents through an MCP server. The goal: an agent asks Prowl Agent for bounded, cited context instead of re-reading large parts of the rice.

This is **not** a generic software code-intelligence tool. The valuable relationships in a rice are *cross-file config relationships*: `source`/`include`/`@import`/`require` include-trees, `exec`/autostart chains, keybinding→script invocations, and shared-resource references (colors, fonts, paths, theme variables). Those are what `blast_radius`, `entrypoints_for`, and `file_relations` must answer.

### Target domain (languages/formats)

Linux ricing only. M1 indexes:

- **Scripting:** Lua, Python, Bash/Shell
- **Styling:** CSS, SCSS
- **Structured config:** TOML, YAML, JSON/JSONC, INI
- **Widgets:** QML (Qt Quick / Quickshell / KDE Plasma)
- **Bespoke WM config family:** Hyprland (`hyprland.conf` via the `hyprlang` grammar) + a generic line-oriented extractor for sway/i3 `config`, rofi `rasi`, polybar ini, kitty/alacritty, dunst, picom (`key=value` / sections / `source` / `exec`).

Deferred to later milestones: C++ (M5), dedicated rofi-`rasi`/sway grammars (M5), Nix/vimscript (future).

### Non-negotiable product invariants

1. **Local-first & deterministic by default.** All structural queries are deterministic (stable ordering, no LLM in the path). The only non-deterministic capability is the optional M2 semantic layer, which is opt-in and clearly marked.
2. **The assist model cannot make decisions.** When the M2 AI layer is enabled, the small model is a retrieval *assistant* only. It is never an MCP tool, never replies to the agent directly, and emits only type-constrained outputs (see §10). The intelligent agent always receives structured, cited results and makes every decision.
3. **Per-folder, self-contained.** Each initialized folder owns its index; Prowl Agent's own state lives in a dotfolder inside that folder and is auto-ignored.

---

## 2. Milestones

- **M1 — Indexed Core (this document):** CLI (`init` wizard, `status`, `help`, agent-launched `serve`); per-folder workspace + global registry + auto-ignore; SQLite schema (graph + FTS5 + dormant chunk/vector tables); Tree-sitter indexing for the M1 language set; hash-based incremental indexing; the 12 core structural queries; MCP stdio server; agent injection.
- **M2 — AI-assist (hooks built in M1):** embeddings + `sqlite-vec` KNN + reranker + assistant model via Ollama; exposes `smart_search` and upgrades `similar_code`.
- **M3 — Doctor:** deterministic diagnostics from the graph (cyclic includes, fan-in/out risk, oversized modules, missing tests on critical paths, stale doc links, forbidden layer crossings, high-churn hotspots via git).
- **M4 — Broader semantics:** richer hybrid ranking, cross-rice similarity, optional external vector DB if `sqlite-vec` is outgrown.
- **M5 — Daemon & reach:** long-running service with file-watcher, git-diff fast path, additional `inject-agent` targets, C++ and dedicated bespoke grammars.

### M1 acceptance criteria

Index fixture rices (a Hyprland rice, a sway rice, a waybar+CSS setup, an nvim Lua config, a QML widget) and a vendored real public rice, then for each of the 12 core queries produce correct, compact, cited (`file:line`) results. Incremental re-index reprocesses only changed files and keeps the graph correct. The MCP server answers `tools/call` over stdio. `init` completes the wizard, writes a working `.mcp.json` + agent instructions, and gitignores `.prowl/`.

---

## 3. CLI / UX

User-facing commands are intentionally minimal: **`init`, `status`, `help`**. The MCP server (`serve`) is a hidden subcommand launched by the injected config, not typed by users.

### `prowl-agent init` — interactive setup wizard

TUI built with `charmbracelet/huh`. Steps:

1. **Detect** repo root (walk up for `.git`, else cwd) and infer the rice *profile* from markers (`hypr/`, `sway/`, `waybar/`, `nvim/`, `*.qml`, `rofi/`, …).
2. **Create workspace** `.prowl/` (config, rules, db, logs).
3. **AI-assist step:** explain benefits (semantic/fuzzy search, reranked + compacted context) and offer **Enable / Skip**. If enabled: detect Ollama (offer install instructions if absent), then pull default models. If skipped: vector tables stay dormant; everything structural still works.
4. **First index** (progress shown in the TUI).
5. **Inject** MCP config + agent instructions (§8.3).
6. **Auto-ignore:** append `.prowl/` to the repo `.gitignore` (create if absent).

Re-running `init` is idempotent: it reconfigures, re-injects, and re-indexes without duplicating state. Non-interactive overrides exist for scripting: `--with-ai` / `--no-ai` skip the AI prompt; `--yes` accepts defaults.

### `prowl-agent status`

- **From anywhere:** read the global registry and list every initialized folder with: path, index freshness (last indexed, dirty file count), file/symbol/edge counts, detected languages, and AI status (enabled? which models? where they live).
- **Inside a project:** detailed single-project view.
- `--json` emits machine-readable output.

### `prowl-agent help`

Generated help (cobra). Hidden internal commands (`serve`) are not listed.

### `prowl-agent serve` (hidden / agent-launched)

Starts the MCP stdio server. Resolves `.prowl/` from cwd by walking up. On startup it runs an incremental re-index (cheap after the first pass) in the background and serves immediately, reporting `indexing` in `status()` until done. Exposes a `reindex` MCP tool for explicit refresh.

---

## 4. Workspace & storage model

- **Per-folder `.prowl/`** inside the project:
  - `config.toml` — languages, ignore globs, AI settings (enabled, model names, Ollama base URL), index options.
  - `rules.toml` — architecture/ricing rules (starter set generated at init; consumed by `architecture_violations` and M3 doctor).
  - `index.db` — SQLite (WAL mode) holding all structural, FTS, and (when AI enabled) vector data.
  - `logs/` — serve/index logs.
- **Global registry** at `$XDG_STATE_HOME/prowl-agent/registry.json` (default `~/.local/state/prowl-agent/registry.json`): array of `{ root, created_at, ai_enabled, last_status }`. Updated on `init`/`serve`. Powers `status` from anywhere. Registry is advisory; the per-folder `.prowl/` is the source of truth.
- **Models** are global (Ollama-managed in its own store); `config.toml` records which models a project uses.

### Auto-ignore rules

- The indexer **always** excludes `.prowl/` and honors `.gitignore` + `config.toml` ignore globs.
- `init` appends `.prowl/` to the repo `.gitignore` (idempotent; creates the file if missing).
- Backend state (`index.db`, logs, caches, embeddings) is never committed or indexed.
- Agent-facing files (`.mcp.json`, `AGENTS.md` content) remain visible and are written with a portable `prowl-agent` command on `PATH` so they are committable and machine-independent.

---

## 5. Data model (SQLite)

A generic node/edge core keeps the schema flexible for M2 vectors and M3 doctor without migration churn. Endpoints are `(type, id)` pairs where `type ∈ {file, symbol, resource}`.

```sql
-- files: one row per indexed file
files(
  id INTEGER PRIMARY KEY,
  rel_path TEXT UNIQUE NOT NULL,      -- relative to project root
  lang TEXT NOT NULL,                 -- detected language/format id
  role TEXT,                          -- inferred: wm-config|bar|terminal|theme|script|widget|...
  size INTEGER NOT NULL,
  hash TEXT NOT NULL,                 -- xxhash of contents (change detection)
  mtime INTEGER NOT NULL,
  indexed_at INTEGER NOT NULL
)

-- symbols: language-agnostic definitions
symbols(
  id INTEGER PRIMARY KEY,
  file_id INTEGER NOT NULL REFERENCES files(id) ON DELETE CASCADE,
  name TEXT NOT NULL,
  kind TEXT NOT NULL,                 -- function|class|component|qml_id|config_section|keybind|setting|...
  signature TEXT,
  start_line INTEGER NOT NULL,
  end_line INTEGER NOT NULL,
  parent_id INTEGER REFERENCES symbols(id) ON DELETE CASCADE
)

-- resources: shared values referenced across files
resources(
  id INTEGER PRIMARY KEY,
  kind TEXT NOT NULL,                 -- color|font|path|env|keysym|theme
  name TEXT,                          -- e.g. "--accent", "$mainMod" (nullable for literals)
  value TEXT,                         -- e.g. "#1e1e2e"
  file_id INTEGER REFERENCES files(id) ON DELETE CASCADE,
  line INTEGER
)

-- edges: the graph
edges(
  id INTEGER PRIMARY KEY,
  src_type TEXT NOT NULL,             -- file|symbol|resource
  src_id INTEGER NOT NULL,
  dst_type TEXT,                      -- nullable when unresolved
  dst_id INTEGER,
  kind TEXT NOT NULL,                 -- includes|defines|references|execs|autostarts|binds|uses_resource|declares_resource|calls
  file_id INTEGER REFERENCES files(id) ON DELETE CASCADE,
  line INTEGER,
  resolved INTEGER NOT NULL DEFAULT 0,
  raw TEXT                            -- original string (path/var/cmd) for dangling detection
)

-- text chunks for FTS (and M2 embeddings)
chunks(
  id INTEGER PRIMARY KEY,
  file_id INTEGER NOT NULL REFERENCES files(id) ON DELETE CASCADE,
  start_line INTEGER NOT NULL,
  end_line INTEGER NOT NULL,
  text TEXT NOT NULL
)

-- FTS5 virtual tables (external-content over chunks/symbols)
fts_chunks  USING fts5(text, content='chunks', content_rowid='id')
fts_symbols USING fts5(name, signature, content='symbols', content_rowid='id')

-- meta / config
meta(key TEXT PRIMARY KEY, value TEXT)   -- schema_version, last_full_index, embed_model, embed_dim, ...
```

**M2-dormant tables** (created lazily when AI is enabled; absent otherwise so the structural build carries no vector cost):

```sql
vec_chunks USING vec0(embedding float[<dim>])   -- sqlite-vec; rowid == chunks.id
embeddings_meta(model TEXT, dim INTEGER, built_at INTEGER)
```

Indexes: `edges(dst_type,dst_id,kind)`, `edges(src_type,src_id,kind)`, `edges(resolved)`, `symbols(name)`, `symbols(file_id)`, `resources(name)`, `files(role)`.

---

## 6. Indexing pipeline

`internal/index` orchestrates; `internal/parse` + `internal/graph` do the work.

1. **Walk** the project, ignore-aware (`.prowl/`, `.gitignore`, config globs).
2. **Per file:** compute `xxhash` of contents. If unchanged vs stored `hash`, skip. Otherwise detect language (extension + shebang + `go-sitter-forest` filetype hints), parse, and run the language **Extractor** to produce: symbols, resources, raw edges (with `raw` strings + lines), and text chunks. Upsert into the DB; rebuild FTS rows for the file.
3. **Removal:** delete `files` rows (cascades) for paths no longer present.
4. **Resolution passes** over the changed set + edges whose `raw` could now resolve:
   - **Includes:** resolve `source=`, `include`, `@import`, `require()`, sway `include` → target `file_id`. Normalize `~`, relative paths (relative to the including file's dir), and Lua `require("a.b")` → `a/b.lua` search.
   - **Exec/keybind:** from WM configs, parse `exec`/`exec-once`/autostart and `bind = MODS, KEY, exec, <cmd>`; tokenize the command string; resolve referenced script/binary path → `file_id` (or mark external). Create a `keybind` symbol linked via `binds`/`execs` edges.
   - **Resources:** collect declarations (CSS `--var`, config `$var`, palette files, named colors) and usages (`var(--x)`, `$x`, hardcoded hex literals). Link usage→declaration via `uses_resource`/`declares_resource`. Hardcoded literals that match a declared value are flagged candidates for M1's `architecture_violations` ("use the variable").
5. Unresolved references stay as `resolved=0` edges with their `raw` string → dangling-reference signal.

Incremental + idempotent. The whole pipeline is pure functions over file content where possible, to keep extractors unit-testable.

---

## 7. Parser layer

- Bindings: `github.com/alexaandru/go-tree-sitter-bare`.
- Grammars: **per-grammar** modules `github.com/alexaandru/go-sitter-forest/{lua,python,bash,css,scss,json,yaml,toml,ini,hyprlang,qmljs}` (import only what we need to keep the binary small; all confirmed available, including `hyprlang` and `qmljs`).
- **`Extractor` interface** (one per language/format): given file bytes + parsed tree, return `(symbols, resources, rawEdges, chunks)`. Implementations use Tree-sitter `.scm` queries against `go-tree-sitter-bare`'s query API.
- **Generic config extractor:** a line-oriented fallback (no grammar) for bespoke `key=value` / section / `source` / `exec` formats (sway/i3, rofi rasi, polybar, kitty, alacritty, dunst, picom). It implements the same `Extractor` interface so M5 can swap real grammars in without touching callers — satisfying the spec's "isolate the parser behind a stable internal API."
- Language detection: extension map + shebang sniff + forest filetype hints, centralized so it is testable and overridable via `config.toml`.

---

## 8. Query layer & MCP interface

### 8.1 The 12 core queries (ricing semantics)

All return compact JSON with `file:line` provenance, stable ordering, bounded result counts.

| Tool | Behavior |
|---|---|
| `find_symbol(name)` | Exact + FTS match over `symbols`; returns id, file, line, kind, signature. |
| `find_references(symbol_id)` | Incoming `references`/`uses_resource` edges to the symbol/resource. |
| `find_callers(symbol_id)` | Incoming `execs`/`binds`/`calls`/`includes`/`require` edges (who invokes/includes this). |
| `find_callees(symbol_id)` | Outgoing `execs`/`calls`/`includes`/`require` edges (what this invokes/includes). |
| `file_relations(path)` | Include neighbors + shared-resource neighbors + symbols defined in the file. |
| `blast_radius(path_or_symbol)` | Transitive **incoming** closure over `includes` + `references` + `execs` via a recursive CTE; returns affected files ranked by distance. |
| `entrypoints_for(path)` | Roots of the include/exec graph reachable to `path` (session/WM entry, autostart chain). |
| `tests_for(path_or_symbol)` | Best-effort: configs/scripts that reload/validate/launch the target. Honestly thin for ricing — flagged `limited` in output. |
| `similar_code(query)` | M1: FTS-ranked snippets. M2: vector KNN + rerank (same tool, upgraded). |
| `architecture_violations()` | M1 subset: dangling include/exec/resource refs + orphan scripts (defined but never invoked/included) + hardcoded-literal-where-variable-exists. M3 expands. |
| `repo_hotspots()` | M1: structural — highest fan-in files, largest files, most-referenced resources. M3 adds git-churn. |
| `status()` | Index freshness, counts, languages, coverage (parsed vs skipped), AI status. |

### 8.2 MCP server

- SDK: `github.com/modelcontextprotocol/go-sdk` v1.6.1, **stdio** transport.
- One tool per core query (snake_case names above), each with a JSON-schema input and compact JSON output.
- Resources: `prowl://status`, `prowl://rules`, `prowl://file/{path}` (symbols + relations for a file).
- Plus a `reindex` tool.
- Degradation: if the index is missing/stale, tools return a clear `{status:"indexing", ...}` payload, never an opaque error.

### 8.3 Agent injection (during `init`)

- Write a generic `.mcp.json` at repo root registering the `prowl-agent serve` MCP server (portable command on `PATH`).
- Write agent instructions (an `AGENTS.md` section or `.prowl/agent-instructions.md` referenced from `AGENTS.md`) telling the agent to **prefer Prowl Agent graph/index queries first** and only open raw files after structured context has narrowed the search space.
- M5 extends injection to more environments (Cursor, Claude, etc.).

---

## 9. Determinism & testing

- Structural path is fully deterministic: queries sort results; no LLM involved.
- **Tests (real SQLite in tmp dirs; no mocks):**
  - Per-extractor unit tests: fixture file → expected symbols/resources/edges.
  - Resolution-pass tests: include tree, exec/keybind chains, resource links, dangling detection.
  - Store tests: schema migration, FTS query correctness, recursive-CTE `blast_radius`.
  - Query-layer tests: one per core op against fixtures → expected compact result.
  - MCP integration test: spawn `serve` over stdio, `initialize` → `tools/call` → assert JSON.
  - Incremental test: index, edit one file, re-index, assert only the delta reprocessed and the graph stays correct.
  - Dogfood snapshot: index a vendored public rice and snapshot key query outputs.
- Fixtures live under `testdata/` as small, realistic mini-rices.

---

## 10. AI-assist layer (M2 — hooks built in M1)

Built second per the approved sequencing, but its seams exist in M1 (dormant `vec_chunks`/`embeddings_meta` tables, `Inferencer` interface, `config.toml` AI settings, `model` wizard step).

- **Runtime:** Ollama-orchestrated behind an `Inferencer` interface (`Embed`, `Generate`, `Rerank`). Prowl Agent detects Ollama, offers install, pulls models in the wizard, and calls the local HTTP API (`http://localhost:11434`, configurable). The interface keeps llama.cpp / OpenAI-compatible endpoints as future drop-ins.
- **Vector store:** `sqlite-vec` `vec0` virtual table in the same `index.db` via `github.com/asg017/sqlite-vec-go-bindings/cgo` (shares the `mattn/go-sqlite3` connection; `sqlite_vec.Auto()` + `SerializeFloat32`). No external vector DB.
- **Default models (configurable):**
  - Embedding: `Qwen3-Embedding-0.6B` (1024-dim, Matryoshka-shrinkable, instruction-aware, MTEB-Code 75.41). Low-RAM fallback: `nomic-embed-text` (137M).
  - Reranker: `Qwen3-Reranker-0.6B` (cross-encoder), enabling two-stage retrieve→rerank.
  - Assistant generator: `gemma3:4b` default; 1–2B tier (`gemma3:1b` / `qwen3:1.7b` / `SmolLM3-3B`) for low-RAM machines.
- **Retrieval flow (`smart_search`/`similar_code`):** FTS + vector KNN candidate gen → optional rerank → optional extractive snippet compaction → return ranked, **cited** results to the agent.

### The "cannot make decisions" invariant (enforced architecturally)

- The assistant model is **never** registered as an MCP tool and **never** returns text to the agent directly.
- It is an internal stage of Prowl Agent's retrieval tools, with **type-constrained outputs only**:
  - rewritten query strings (for fuzzy expansion),
  - reranked candidate-ID orderings,
  - extractive snippet selections (line ranges from already-retrieved chunks).
- It never plans, edits, chooses files to change, or emits free-form answers.
- Temperature 0 and fixed prompts to maximize reproducibility.
- The intelligent agent always receives structured, cited retrieval results and makes every decision.

---

## 11. Dependencies (grounded)

- Go 1.26, cgo enabled, Linux-only.
- `github.com/mattn/go-sqlite3` (build tag `sqlite_fts5`) — SQLite + FTS5.
- `github.com/alexaandru/go-tree-sitter-bare` + `github.com/alexaandru/go-sitter-forest/{lua,python,bash,css,scss,json,yaml,toml,ini,hyprlang,qmljs}`.
- `github.com/modelcontextprotocol/go-sdk` v1.6.1 — MCP stdio.
- `github.com/charmbracelet/huh` (+ `bubbletea`) — init wizard TUI.
- `github.com/spf13/cobra` — command dispatch (hidden internal commands).
- `github.com/BurntSushi/toml` — config/rules.
- `github.com/cespare/xxhash/v2` — file-content hashing.
- **M2 only:** `github.com/asg017/sqlite-vec-go-bindings/cgo` + Ollama HTTP (`net/http`).
- Module path: `github.com/prowl-agent/prowl-agent` (placeholder; renamable before first publish).

---

## 12. Package layout

```
cmd/prowl-agent/           # entry point
internal/cli/              # init wizard, status, help (cobra + huh)
internal/config/           # config.toml + rules.toml load/save
internal/workspace/        # .prowl/ creation, global registry, gitignore/auto-ignore
internal/index/            # walk, hash, incremental orchestration
internal/parse/            # forest loader + language detection
internal/parse/extract/    # per-language Extractors + .scm queries + generic config extractor
internal/graph/            # node/edge model + resolution passes (includes/exec/resources)
internal/store/            # schema, migrations, FTS, CRUD, query SQL
internal/query/            # the 12 core query ops
internal/mcp/              # MCP server, tool registry, JSON schemas
internal/assist/           # M2: Inferencer interface + Ollama client (interface stubs in M1)
internal/doctor/           # M3: stub interfaces only in M1
testdata/                  # fixture mini-rices + vendored public rice
```

---

## 13. Risks & mitigations

- **Best-effort resolution (not type-checked).** Ricing references resolve by path/name/string heuristics; some will be ambiguous. Mitigation: keep `raw` on every edge, mark `resolved`, expose ambiguity rather than guessing; dangling refs become a feature (doctor signal).
- **cgo build complexity.** Tree-sitter + SQLite (+ sqlite-vec) are cgo. Mitigation: Linux-only scope removes cross-platform pain; document the C-toolchain prerequisite; cache builds.
- **Grammar/version drift in `go-sitter-forest`.** Mitigation: pin exact module versions per grammar; CI test that each grammar parses its fixtures.
- **`go-sitter-forest` binary size if over-imported.** Mitigation: import only the M1 grammars as individual modules; never the bulk `forest` package.
- **Ollama absent on user machines.** Mitigation: AI is opt-in; structural features fully work without it; wizard gives clear install guidance and degrades gracefully.
- **MCP SDK API evolution.** Mitigation: pin v1.6.1; isolate SDK usage behind `internal/mcp`.

---

## 14. Out of scope for M1

C++ and dedicated rasi/sway grammars; git-diff-aware incremental fast path; long-running daemon + file-watcher; full doctor diagnostics; additional inject-agent environments; external vector DB. All are named milestones (M3–M5) and the schema/APIs here are designed to accommodate them without breaking changes.
