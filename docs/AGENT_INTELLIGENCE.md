# Agent intelligence

Prowl is a local code-intelligence sidecar, not an agent runtime or model gateway.
It never rewrites its source, accepted project policy, permissions, or credentials
as part of learning. Its automatic global brain provides self-improving
observational retrieval: retaining scoped observations and feedback, checking
evidence, consolidating useful recipes, and retiring obsolete advice. It does not
train model weights or generate accepted policy.

## Start small

```sh
prowl agent boot --response-bytes 3072
prowl capabilities search context
prowl context search "where is request cancellation handled" --response-bytes 8192
prowl batch --requests '[{"question":"request cancellation"},{"question":"timeout tests"}]' --response-bytes 12000
prowl traverse internal/application/project.go --direction in --depth 2
prowl orient
```

Recognized Git/worktree and supported manifest projects require no `prowl init`
or project-local source cache. Unknown markerless folders need explicit
`prowl brain projects attach PATH`. Bootstrap reads identity, last published
metadata, and bounded current memory without source indexing, a legacy source
database snapshot, or model/helper startup. Actual code queries refresh the
current worktree's source before answering. Batch reads share one published source
generation and primary reviewed-knowledge snapshot; they accept only context
questions or pinned IDs, not executable commands. Repeated evidence is represented
by references to earlier queries in that batch.

Start with the small boot reply, discover matching workflow metadata, then fetch
only the relevant manifest and evidence. TOON is the agent-facing default; JSON
request arrays above are programmatic batch input, not a reason to request JSON
output or preload the whole catalog. MCP likewise advertises tools and serves
memory without source startup; actual code tools initialize lazily.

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

## Automatic global brain

Learning is enabled by default and stores minimized observations locally without
project initialization. Current recall combines the exact current worktree with
policy-eligible reusable observations; cross-project sharing is off by default.
Named-project or all-project recall is explicit and does not widen session access.
Stable opaque project/worktree IDs distinguish clones and linked worktrees;
globally qualified references are the recovery surface, not paths or bare IDs.

There are three distinct layers:

- **Automatic observations:** owned canonical OKF notes with evidence, trust,
  freshness, feedback, expiry, and supersession. Foreground bounded work journals,
  folds, consolidates, and retires observations automatically.
- **Durable notes:** explicit user notes and a generated editable project overview.
  Human annotations outside owned generated blocks survive updates. These notes
  are not blindly expired or reconstructed.
- **Accepted project policy:** optional reviewed OKF decisions and claims managed
  by `prowl knowledge`. Automatic learning never accepts, overwrites, or deletes
  this layer. `prowl knowledge init` scaffolds only that optional bundle.

Canonical Markdown is authoritative; the global catalog/FTS and model-keyed
vectors are derived memory projections. Source indexes are separately managed per
worktree and also retain outputs and usage, so their databases are not disposable.
See [the brain guide](KNOWLEDGE.md) for layout, migration, editable notes, explicit
Obsidian binding, and the complete privacy/deletion controls.

Navigation learns source locations after repeated observations of the same
current anchors. This verifies locations, not relevance, semantic correctness,
or runtime behavior. Agent claims and reported causes remain labeled; failure
followed by success does not prove causality. Negative feedback retires a recipe;
automatic lookups and agent feedback cannot revive it. Helpful feedback supplies
a bounded recall preference. Reusable consolidation requires explicit sharing
permission and evidence-backed observations, not policy promotion.

```sh
prowl brain status
prowl brain recall "cancellation" --response-bytes 8192
prowl brain show '<qualified-ref>' --offset 0 --bytes 4096
prowl brain feedback '<qualified-ref>' --outcome wrong
prowl learn handoff --session task-42
prowl brain maintain
```

For programmatic observation producers, event-v1 JSON remains supported:

```sh
printf '%s\n' '{"v":1,"kind":"correction","origin":"user","topic":"build","summary":"Build with the sqlite_fts5 tag."}' | prowl learn ingest
```

`ingest` accepts an object, array, or JSONL, bounded to 1 MiB and 200 events.
Kinds are `query`, `correction`, `lesson`, `tool_result`, `feedback`, and `handoff`.
Evidence supplies a project-relative `path`, symbol or line range, and optional
expected `content_hash`. Mismatches are never silently replaced with current
evidence. Feedback/supersession resolve only owner-authorized records; global
references remain qualified. Command strings are data, never executed.
Stable `producer_id`, `epoch`, and `event_id` fields deduplicate retries/replays.
After explicit owner re-enablement, `learn ingest --admission '<token>'` allows
new explicitly opted-in events; `origin=user` alone grants no such authority.
Native hooks never automatically inherit admission tokens.

Recall excludes expired, superseded, contested, and stale automatic records.
`--include-stale` is diagnostic. Handoffs require the same project, worktree,
and nonempty session; use `PROWL_SESSION_ID` consistently or pass `--session`.
Handoffs normally expire after seven days. Foreground bounded maintenance applies
retention and resumes pending work; it is not a daemon or a full-vault scan.

Optional `learning.toml` lives in the effective project settings directory
(existing `.prowl` when present, otherwise managed settings):

```toml
enabled = true
max_records = 2000
retention_days = 90
query_threshold = 2
```

Set `PROWL_LEARNING=off` to disable automatic ingestion and recall; explicit
durable notes and reviewed policy remain separate. Sensitive projects disable
memory, sharing, and vault binding. Excluded projects cannot automatically
register/index. Minimized observations reject known secret-shaped payloads before
journaling, but this heuristic is not complete data-loss prevention. Do not feed
credentials, raw prompts, or transcripts into memory. No source/model network
request is made by default; helpers and optional downloads require explicit action.

Forget removes selected owned automatic content and derived descendants and
installs non-content replay barriers, including pending/legacy reimport paths.
It never deletes accepted policy or durable user notes. Edited/conflicting
automatic files are preserved and reported; busy-reader WAL and unavailable or
edited legacy remnants can leave purge pending. Retry with the returned operation
ID. Complete application-owned cleanup is not erasure of exports, backups,
snapshots, SSD blocks, or data held by other processes. Only explicit owner
re-enablement admits new learning after forget; automatic replay cannot.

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

Claude hooks provide session discovery, explicit corrections, and tool outcome
observations. By default, outcomes retain only fixed outcome/routing text and
command digests. Output text and handoffs require `PROWL_CAPTURE_OUTPUT=1`.
Hooks are fail-open and never follow transcript paths, execute recorded commands,
or turn a denied approval into a code lesson.

## Recoverable tool output

```sh
some-command | prowl artifacts ingest --title build-log
prowl artifacts search "undefined symbol"
prowl artifacts get <output-handle> --offset 0 --bytes 4096
prowl artifacts prune
prowl artifacts prune --all --yes
```

Ingestion reads stdin; it never executes `some-command` itself. New handles use
`output:v1/<project-id>/<worktree-id>:<digest>` and bind the exact stable owner.
Authorized historical handles remain recoverable after migration or relocation;
bare digests and foreign handles are rejected. Inputs are UTF-8 text, at most
8 MiB. Defaults retain at most 1,000 outputs and 64 MiB for seven days; ingest
flags can change those limits. Recovery uses exact retained UTF-8 byte windows with an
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
prowl models list
prowl models status
prowl models install potion-base-8M --accept-license
prowl models verify potion-base-8M
prowl models evaluate --models bundled,potion-base-8M
PROWL_KNOWLEDGE_MODEL=potion-base-8M prowl context search "retention policy"
```

A persistent companion can be selected with `[ai] knowledge_model =
"potion-base-8M"` in the effective project `config.toml` (legacy `.prowl` when
present, otherwise managed settings). It is a separate prose space; code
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
