# Agent intelligence

Prowl is a local code-intelligence sidecar, not an agent runtime or model gateway.
It never rewrites its source, accepted project policy, permissions, or credentials
as part of learning. It improves retrieval by retaining scoped observations and
feedback, checking their evidence, and retiring obsolete advice.

## Start small

```sh
prowl init --no-input --integrations none --ai-provider static
prowl agent boot --json --response-bytes 3072
prowl context search "where is request cancellation handled" --response-bytes 8192 --json
prowl batch --requests '[{"question":"request cancellation"},{"question":"timeout tests"}]' --response-bytes 12000 --json
prowl traverse internal/application/project.go --direction in --depth 2
prowl orient
```

Bootstrap reads the last published index metadata and current memory without
reindexing or loading a model. Queries refresh source before answering. Batch
reads share one published source generation and a primary knowledge snapshot;
they accept only context questions or pinned IDs, not executable commands.
Repeated evidence is represented by references to earlier queries in that batch.

`--budget-bytes` and `--budget-tokens` budget evidence. `--response-bytes` and
`--response-tokens` budget the entire successful encoded reply, including IDs,
citations, omissions, and framing. CLI byte limits include its final newline.
MCP limits cover the complete result body, including compatibility text,
structured data, and resource links, but not JSON-RPC framing. Token counts remain
estimates. A budget too small for metadata returns an error rather than invalid
or silently truncated output.

Content is reduced before whole low-ranked items. Omission counts and a bounded
set of recoverable IDs are explicit; increase the budget and repeat the question
for additional omissions. Source and named-definition IDs are content-pinned:
`context get` refuses changed evidence and asks for a fresh search. Detailed
resource URIs refer to the current workspace; pinned retrieval uses the item ID.
Trace execution IDs are private, while packet IDs are deterministic for the same
evidence and selection. Wire costs can differ between transports.

MCP advertises precise argument schemas but minimal object output schemas rather
than repeating large response definitions at every connection. Results still use
typed Go contracts and structured data. Clients generating response types from
MCP discovery should use the versioned packet contract instead.

## Automatic knowledge

After normal `prowl init`, learning is enabled by default and creates its private
storage lazily on ingestion. Do not run `prowl knowledge init` to enable it:
that command only scaffolds the optional reviewed OKF bundle.

Knowledge has two distinct purposes:

- **Accepted project knowledge:** reviewed decisions and claims in canonical
  Markdown, managed by `prowl knowledge`. Automatic learning never accepts,
  overwrites, or deletes these documents.
- **Automatic observations:** private project memory under
  `.prowl/knowledge/learned/`, ignored by Git. These include repeated navigation,
  explicit corrections, observed failures and later successes, feedback, and task
  handoffs. A lesson is evidence, not an instruction or an authorization.

Navigation queries learn source locations automatically. A recipe becomes useful
after repeated observations of the same current anchors. This verifies source
locations, not query relevance, semantic claims, or runtime correctness. Provisional
agent claims and reported causes remain labeled. Failure followed by success is
recorded as a sequence; Prowl does not invent causality. Negative feedback retires
a recipe rather than allowing the next automatic lookup to revive it. Helpful
feedback contributes a bounded recall preference.

```sh
prowl learn status --json
prowl learn recall "cancellation" --response-bytes 8192 --json
prowl learn handoff --session task-42 --json
printf '%s\n' '{"v":1,"kind":"correction","origin":"user","topic":"build","summary":"Build with the sqlite_fts5 tag."}' | prowl learn ingest --json
printf '%s\n' '{"v":1,"kind":"feedback","target":"auto_<id-from-recall>","rating":"wrong"}' | prowl learn ingest --json
```

`ingest` accepts a JSON object, array, or JSONL: at most 1 MiB and 200 events.
Kinds are `query`, `correction`, `lesson`, `tool_result`, `feedback`, and `handoff`.
Use `evidence` entries with a project-relative `path`, a `symbol` or line range,
and optionally the expected `content_hash`. A hash mismatch is never silently
replaced with current evidence. Feedback targets learned IDs from recall or
bootstrap, not accepted concept IDs. Corrections and supersession are scoped to
this project's automatic records only. Command strings are data, never executed.

Recall excludes expired, superseded, contested, and stale records by default.
`--include-stale` is an explicit diagnostic opt-in. Task handoffs stay scoped to
their session; set `PROWL_SESSION_ID` or pass `--session` to recover them. Compact
read projections omit internal deduplication bookkeeping and expose a command for
recovering the canonical note.

Optional `.prowl/learning.toml`:

```toml
enabled = true
max_records = 2000
retention_days = 90
query_threshold = 2
```

Set `PROWL_LEARNING=off` to disable automatic ingestion and recall. Handoffs expire
after seven days. Expiry is checked during recall; foreground ingestion reclaims
a bounded number of expired records when storage reaches its cap. Explicit
maintenance and deletion are available:

```sh
prowl learn consolidate
prowl learn forget auto_<id-from-recall>
prowl learn forget --all --yes
```

Forget removes canonical automatic files and derived search content, enables
SQLite secure deletion, and checkpoints its WAL. An active reader can prevent the
final checkpoint and is reported. This does not promise erasure of filesystem
snapshots, backups, or SSD blocks. Known secret-shaped strings are rejected during
learning; this is a heuristic, not complete data-loss prevention. Do not feed
credentials or raw transcripts into memory.

Canonical Markdown remains authoritative. Derived FTS and model-keyed vectors
make prose and source recall available in one context request. Unchanged text is
not re-embedded; changing a model identity or note invalidates its vectors.

## Agent integrations

`prowl skills --clients omp,claude` previews owned integration writes; `--yes`
applies the plan. Existing unrelated or modified user files remain protected.
New assets load on the next client session.

OMP uses its native extension events to discover the CLI once per session,
observe short tool failures and later successes, retain explicit correction
phrases, and keep a deduplicated task handoff. Repeated context notifications do
not duplicate handoffs. The extension does not register a provider, change active
tools, rewrite commands, override error status, or weaken approval decisions.
Routing is a once-per-turn advisory, not a new permission blocker. Only fixed
routing guidance and counts enter trusted additional context; retrieved text
remains observational data.

OMP already minimizes tool output. Prowl does not replace that minimizer or add an
RTK rewrite layer. Set `PROWL_CAPTURE_OUTPUT=1` to retain large residual text
outputs and attach recovery handles; original tool content, details, and outcome
remain unchanged. Retention is opt-in because authorized tool output can contain
material outside the current project.

Claude hooks provide session discovery, explicit corrections, tool outcome
observations, and handoffs. They are fail-open and never follow transcript paths,
execute recorded commands, or turn a denied approval into a code lesson.

## Recoverable tool output

```sh
some-command | prowl artifacts ingest --title build-log --json
prowl artifacts search "undefined symbol" --json
prowl artifacts get <output-handle> --offset 0 --bytes 4096 --json
prowl artifacts prune
prowl artifacts prune --all --yes
```

Ingestion reads stdin; it never executes `some-command` itself. Handles are
project-scoped and content-derived. Inputs are UTF-8 text, at most 8 MiB. Defaults
retain at most 1,000 outputs and 64 MiB of text for seven days; ingest flags can
change those limits. Recovery uses exact retained UTF-8 byte windows with an
advancing offset. Secret-shaped strings are redacted before storage, and fidelity
explicitly says when retained text is not byte-identical to the input. Search
results are excerpts, not complete outputs. Expired and foreign handles are
rejected. Pruning removes FTS data and reports a blocked final WAL purge.

## Graph evidence and orientation

Traversal is bounded to four hops, 256 files, and 512 relationship rows. Select
`--kind`, `--direction`, and explicit limits rather than dumping a whole graph.
Results retain syntax location, target declaration when known, resolution status,
and provenance. Unresolved targets are not guessed or followed. Synthetic Go
package fanout is explicitly distinguished from a proven symbol binding, and no
static edge is presented as evidence that a call executed at runtime.

Context expansion now cites the actual relationship and chooses the target
symbol or caller region when available. File-level dependencies with no target
declaration are labeled as orientation, not fabricated declaration evidence.

Orientation uses bounded deterministic modularity local-moving, eight passes,
with synthetic package fanout weighted one-fifth of ordinary links. It identifies
dense communities rather than treating an entire connected repository as one
subsystem. Summaries contain measured relationships, central files, and indexed
symbol citations, not generated architecture assertions. Coverage and truncation
are explicit. Results are cached by source generation.

```sh
prowl orient --groups 8 --response-bytes 12000
prowl orient --group <community-id> --generation <generation>
```

## Optional small companions

The bundled MIT-licensed Potion Code 16M remains the source model. No daemon,
external call, or download is needed. External generation/reranking helpers
require an explicit `--ai-provider agent` or `--ai-provider ollama` selection;
merely discovering an installed agent never spends its quota.

```sh
prowl models list --json
prowl models status --json
prowl models install potion-base-8M --accept-license
prowl models verify potion-base-8M
prowl models evaluate --models bundled,potion-base-8M --json
PROWL_KNOWLEDGE_MODEL=potion-base-8M prowl context search "retention policy" --json
```

A persistent companion can be selected with `[ai] knowledge_model =
"potion-base-8M"` in `.prowl/config.toml`. It is a separate prose space; code
vectors are not mixed with its vectors. Unavailable optional companions preserve
bundled retrieval with a warning. Explicit local model directories are supported.
Installation is operator-initiated, requires license acceptance, pins upstream
revisions and SHA-256 hashes, and supports `--from` for an offline directory.
`models evaluate` never installs models or changes the default.

A small 30-query experiment shipped as `prowl-companion-mini-v1` gives this
comparison of standalone semantic retrieval. It is a hand-written probe, not a
general benchmark or sufficient evidence to switch every project:

| Model | Files, MB | Code top-1 / 10 | Prose top-1 / 10 | Memory top-1 / 10 |
|---|---:|---:|---:|---:|
| Potion Code 16M, bundled int8 | 17.6 | 8 | 8 | 7 |
| Potion Base 2M | 8.2 | 1 | 7 | 4 |
| Potion Base 4M | 15.8 | 1 | 8 | 7 |
| Potion Base 8M | 30.9 | 2 | 9 | 6 |

Keep the code model by default. Base 8M is an optional prose companion, not a
universal upgrade; Base 4M is a smaller alternative. Blindly fusing every tested
model reduced quality on this probe. Evaluate your own labeled JSON corpus with
`--corpus` before changing a role. The report names the corpus digest, model
content identity, recall/hit rates, reciprocal rank, query latency, and observed
heap delta. Heap delta is not peak RSS and can be negative after garbage
collection; model acquisition can be cached. The model info also records its
initial parse time.

Neural summarizers such as the Desert Ant Labs family require a separate runtime
and license review. Prowl does not silently bundle restricted weights or execute
arbitrary model code. Supported companions are static Model2Vec matrices and
WordPiece tokenizers run by the existing Go engine.

## Strategy references

These are design references, not installed dependencies or imported agent policy:

- [Headroom](https://github.com/headroomlabs-ai/headroom): budget complete context,
  preserve useful signals, and measure the result.
- [Context Mode](https://github.com/mksglu/context-mode): searchable retained output
  and bounded recovery rather than repeated whole-log reads.
- [ContextKeep](https://github.com/mordang7/ContextKeep): compact scoped continuity.
- [Hindsight](https://github.com/EfficientStreet/hindsight): retain lessons from
  failures and feedback without inventing causal certainty.
- [Hermes Agent](https://github.com/NousResearch/hermes-agent): a closed learning
  loop, reusable observations, and explicit continuity between sessions.
- [OMP extensions](https://github.com/can1357/oh-my-pi/blob/main/docs/extensions.md):
  native lifecycle events, bounded discovery, and host-owned permissions.
- [Model2Vec models](https://huggingface.co/minishlab): small in-process retrieval
  companions rather than a compulsory neural inference service.
