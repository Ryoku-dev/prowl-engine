# Context packets and MCP v2

Prowl builds one context packet contract for the CLI, MCP clients, and future human interfaces. Retrieval is local and deterministic by default; no external model or provider is required. Recognized projects need no initialization; actual source requests lazily open and refresh only the current worktree's managed index.

## Context packet contract

Use the CLI directly:

```bash
prowl context search "how are authentication tokens validated?" --mode compact --budget-tokens 1800
prowl context get concept:authentication --mode standard --budget-tokens 1800
```

A packet includes:

- schema version `prowl.context/v1`, a deterministic summary, and content-pinned source IDs;
- compact, standard, or explicitly bounded full detail;
- evidence costs plus exact complete-response byte accounting;
- selection reasons, freshness, confidence, and audience;
- citations, a `detail_resource`, and recoverable omitted IDs;
- omission counts such as `budget`, `response_budget`, `duplicate`, and `stale`;
- deterministic packet identity and private execution trace identity.

`--budget-bytes` and `--budget-tokens` cover evidence.
`--response-bytes` (8192 by default) and `--response-tokens` cover the complete
encoded successful reply. MCP budgets include the result body and resource links,
not JSON-RPC framing. Tokens are estimates. Metadata-only budgets that cannot fit
return an error. `full` requests still require an explicit evidence budget.

Retrieval combines:

1. scoped FTS and model-keyed semantic recall over canonical brain notes and reviewed knowledge;
2. lexical and bundled Potion source recall, with exact named definitions;
3. capped one-hop typed relationship evidence in both directions;
4. freshness, confidence, observed feedback, and diversity factors;
5. evidence packing followed by complete encoded-response budgeting.

Generation and reranking helpers require an explicit provider configuration.
Enabling workspace AI alone uses bundled static embeddings, not an installed
agent or Ollama service. An explicitly configured helper may rerank CLI and MCP
context candidates. Missing, timed-out, malformed, or failing rerankers preserve
deterministic retrieval.

Changed anchors lower stale accepted knowledge with an explicit warning.
Stale automatic recipes are excluded by default. Private scoped observations and
reviewed policy are separate; see [agent intelligence](AGENT_INTELLIGENCE.md).

Brain candidates retain globally qualified `brain:v1/<project>/<worktree>/<id>`
references and their originating project, worktree, source revision, evidence,
trust, and freshness. Default memory selection is the current worktree plus
policy-eligible reusable observations; foreign project recall requires explicit
selection. Session notes additionally require the exact current owner and a
matching nonempty session, even under all-project selection. These filters apply
before ranking and limits. A missing source root retains notes without claiming
their evidence is currently verified.

Recover selected memory with `prowl brain show '<ref>'`; follow its canonical
hash, UTF-8 byte windows, omissions, and next offset rather than guessing local
IDs. Qualified non-session references can recover notes outside the checkout;
they do not grant session access. For cross-project commands and privacy controls,
see [knowledge](KNOWLEDGE.md). `PROWL_LEARNING=off` excludes automatic candidates,
not explicit durable notes or accepted policy.

## External evidence in code context

Where policy permits, context may include scoped cached research as the separate
`research` kind, always external-untrusted. It ranks after local items, occupies
at most 25% of search evidence budget, and is excluded from semantic reranking
and provider calls. It is never a verified definition or accepted decision.
Owner/worktree/exact-session, privacy and expiry filters apply before selection.
For `context search` and `context get`, use `--session` to select the exact
session captured by the host, or leave it unset to use `PROWL_SESSION_ID`.

Research items preserve the qualified ref, full normalized-text hash,
`byte_offset` and `byte_end`, provenance and recovery window, not a fabricated
source citation. Recover with `prowl research show <ref> --representation text
--hash <hash> --offset <byte_offset> --limit <bytes>`. Memory-only research
operations bypass source/model initialization; code context retains normal
source freshness checks.

Compact named source hits preserve complete signatures even when bodies do not
fit. A synopsis or an upstream partial body is explicitly incomplete and keeps
its recovery span; a larger budget cannot manufacture missing source. When a
citation has `hash_line_end`, its hash covers only that excerpt while `line_end`
still identifies the full recovery span. Never hash the unavailable tail or
attach a primary digest to unrelated secondary citations.

## MCP surfaces

`prowl serve` retains the historical surface by default:

```bash
prowl serve --mcp-surface legacy  # compatible legacy tools
prowl serve --mcp-surface core    # focused code-intelligence and memory tools
prowl serve --mcp-surface research # optional native evidence tools
prowl serve --mcp-surface all     # legacy, core and research
```

Starting the server, advertising tools, and using memory-only tools do not index
source, migrate a large legacy source database, load a model, or invoke a helper.
The first code request lazily opens the real source services and refreshes the
current project; subsequent source requests retain freshness checks and boundary
errors. This applies to legacy, core, research and all discovery surfaces.
Native Git/research/browser metadata tools use source-free application services;
explicit remote semantic indexing is the exception.

The core tools are:

- `search_context`
- `get_context`
- `analyze_change`
- `propose_knowledge_change`
- `validate_knowledge`
- `search_capabilities`
- `batch_context`
- `recall_knowledge`
- `record_observation` (writes only scoped observations, never accepts policy)
- `output_context`
- `traverse_graph`
- `orient_project`

Read-only tools carry read-only/closed-world annotations. Core results combine typed structured output with first-class MCP resource links. Proposal creation is additive, creates only a review inbox entry, and never accepts canonical knowledge.

### Optional native evidence surface

The `research` surface offers `search_capabilities` and four typed tools:
`explore_repository`, `inspect_git`, `research` and `browser`. Use
`search_capabilities` or CLI capability discovery to choose a workflow; core
does not automatically advertise these native operation schemas. `all` includes
them alongside existing tools.

Native tools whitelist operations and preserve exact owner/session scope,
hashes, immutable revisions, coverage and complete encoded-response limits.
Discover/list does not launch a browser, provider or source model. Network and
state changes are reflected in tool annotations, not presented as closed-world
source reads. MCP does not accept arbitrary executables, process commands,
JavaScript or inferred access to host secrets. Browser screenshots are separately
bounded image results, not base64 inserted into normal text context.

Native structured output wraps each application DTO as `{"result": ...}`.
The complete MCP body, compatibility text, structured copy and optional PNG all
count against `response_bytes` (default 65536; accepted range 512..1048576).
Oversize results fail explicitly, not as apparently complete clipped evidence.

MCP network/provider/mutation decisions need host configuration, not merely a
model argument. `prowl serve` provides `--native-allow-private`,
`--native-allow-state-changes`, `--native-allow-provider-search`,
`--native-allow-local`, `--native-allow-ssh` and `--native-allow-index` opt-ins.
Configure approved endpoints/executables with `--native-searxng-endpoint`,
`--native-chromium-executable` and `--native-obscura-executable`; untrusted page
or repository content cannot choose a host process. CLI explicit flags are not
automatically MCP authorization.

### Resources

Fixed resources:

- `prowl://workspaces`
- `prowl://workspace/current/overview`
- `prowl://workspace/current/knowledge/index`
- `prowl://workspace/current/changes`

Templates:

- `prowl://workspace/current/concept/{id}`
- `prowl://workspace/current/source/{+path}`

Packet source paths are escaped as URI path segments, including slashes and reserved characters. Reads reject lexical traversal, encoded traversal, symlink escape, non-regular files, and files larger than 2 MiB. Resource annotations include audience, priority, and available filesystem modification time.

### Prompts

The server publishes bounded, progressive-disclosure prompts:

- `understand-project`
- `research-topic`
- `review-change`
- `update-knowledge`
- `prepare-implementation`

They instruct clients to begin with overview/index or compact context, then fetch only selected detail resources.

### Optional host capabilities

`search_context` accepts `synthesize: true`. If the client advertises MCP sampling, Prowl requests a summary of a bounded compact projection with a 160-token response limit. Sampling can replace only the packet summary; it cannot alter selected evidence, citations, ranking, budgets, or traces. Unsupported capability, errors, non-text output, and empty output all fall back to the deterministic summary.

For proposal creation, an elicitation-capable client is always asked for human confirmation. Decline, cancel, a missing confirmation field, or elicitation failure blocks the write. Clients without elicitation cannot create proposals through MCP; a human must use `prowl knowledge propose` locally. Ordinary tool arguments are never treated as proof of human approval. Neither path accepts the proposal. Acceptance verifies the proposal's base hash and snapshots the canonical document, index, and log before mutation. A later failure triggers rooted restoration of every snapshot; any restoration failure is joined into the returned error rather than hidden.

## Capability discovery

Built-in manifests expose metadata before workflow details:

```bash
prowl capabilities search context
prowl capabilities get retrieve-context
```

Search is deterministic weighted lexical matching over names, titles, descriptions, and triggers. Manifests declare tools, resources, outputs, privacy, read/write behavior, and version.

Agent bootstrap uses `prowl agent boot` for bounded project/session routing,
memory references, counts, and omissions, not a large startup knowledge dump.
It does not start source indexing or a model. Discover workflow metadata first,
fetch only a matching manifest, then request bounded evidence and selected detail.
Unknown/home/root working directories report unattached and an explicit
`prowl brain projects attach PATH` recipe rather than scanning the drive.

## Privacy-safe traces

Context runs store only:

- a workspace-salted HMAC of the question or requested IDs;
- mode and requested/estimated budgets;
- selected IDs and aggregate omission counts;
- aggregate timing, strategy version, status, and error class;
- creation time and trace ID.

Trace records never contain question text, source bodies, sampled replies, provider
payloads, or secrets. Automatic learning is a separate, opt-out global catalog of
minimized, private, scoped navigation recipes and observations; it is not a trace
or raw transcript store. Aggregate traces are retained for 30 days.
`exact_bytes` remains the exact evidence-field cost; `response_bytes` reports
the complete encoded reply-body cost.

Inspect the safe projection with:

```bash
prowl context traces --limit 20
```

## Deterministic retrieval evaluation

The checked-in corpus is `internal/context/testdata/retrieval-corpus.json`. It contains seven cases: three identifier lookups, three natural-language questions, and one low-signal down-weight case. Most declare two expected sources (including a dependency-neighbor source), one expected concept, a known distractor, required compact-packet evidence, and an 800-token budget; the low-signal case declares one real source against a keyword-dense generated-locale distractor under a tight 120-token budget.

Run the acceptance evaluation:

```bash
go test -tags sqlite_fts5 ./internal/context \
  -run TestRetrievalEvaluationImprovesHitsUnderFixedBudget -count=1 -v
```

Observed on the checked-in seven-case fixture:

| Strategy | Mean recall | Mean distractor-aware precision | Mean required-evidence utilization | Complete evidence | Exposed retrieval operations |
|---|---:|---:|---:|---:|---:|
| scripted grep/file agent | 0.52 | 0.74 | 0.79 | 1/7 | 5.4 |
| scripted existing-Prowl agent | 0.52 | 0.79 | 0.79 | 1/7 | 2.9 |
| lexical packet | 0.52 | 0.79 | 0.79 | 1/7 | 1 |
| graph packet | 0.72 | 0.86 | 1.00 | 1/7 | 1 |
| hybrid knowledge/source/graph | **1.00** | **0.89** | **1.00** | **7/7** | **1** |

All packets stayed under each case's fixed token estimate; hybrid packets used 120 to 179 estimated tokens in this fixture. Operation counts are instrumented by a deterministic scripted-agent harness: each grep/search invocation and each selected file read is counted, while a complete context packet is one tool invocation.

`Complete evidence` means the scripted agent received all declared sources/concepts and required terms. This provider-free benchmark measures the plan's source-hit and tool-operation exit criteria without making an LLM-quality claim; provider-specific agent evaluation remains an optional integration benchmark.

The low-signal case reproduces a real failure: a keyword-dense generated locale table (`i18n/catalog_gen.go`) scores higher on raw lexical overlap than the real `bar/battery.go` widget. The ranker dampens the lexical contribution of low-signal file classes (locale/i18n, generated, lockfiles, minified bundles) unless the query itself names the class, so the real code is surfaced and the distractor is dropped under budget. Prose documentation (Markdown and friends) is dampened more mildly, since a doc can be the answer but should rank below code for a code question. A direct identifier match to such a file is never dampened.

Run timing benchmarks separately:

```bash
go test -tags sqlite_fts5 ./internal/context -run '^$' \
  -bench '^BenchmarkRetrievalStrategies$' -benchtime=100x -count=1
```

One Linux AMD64 run measured roughly 86 µs for lexical/current FTS, 179 µs for graph, and 300 µs for hybrid. Timing is machine-dependent; the acceptance gate is the deterministic quality/budget comparison above.
