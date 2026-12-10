# Agent exploration and secret redaction: design

Five changes, derived from measurements taken while an agent did a full session
of real work in this repository and on `NousResearch/hermes-agent` (8,494 files)
and `microsoft/vscode` (15,568 files). Each is justified by an observed failure,
not by analogy to other tools.

## Measured evidence

### 1. High-signal prose is diluted away by chunk-level scoring

Query: *"keep secrets out of the log file"*. The answer is
`hermes-agent/agent/redact.py`, whose module docstring opens:

> "Regex-based **secret** redaction for **logs** and tool output. Applies pattern
> matching to **mask** API keys, **tokens**, and **credentials** before they reach
> **log files**, verbose output, or gateway logs."

| observation | value |
|---|---|
| Docstring bytes / containing chunk bytes | ~300 / **1,334** (lines 1-40) |
| Rank of `redact.py` in `search` top-50 | **absent from all 50** |
| What did find it | `--smart` only, at **28 s**, by generating `redact sanitize mask filter` |

FTS scores whole chunks with BM25 and the embedder mean-pools whole chunks, so
eight lines of high-signal English are outweighed by thirty lines of imports and
code. The answer is indexed, in prose, and retrieval discards it.

A local LLM rewrite recovered it by translating the query into the code's
vocabulary. That translation already exists in the repository's own doc comments;
generating it per query at 28 s is reinventing an index join.

### 2. `outline` drops the purpose it already has

`def` returns the leading doc comment (verified on `ensureFresh`). `outline`
returns `doc=ABSENT` for every symbol. `outline` is the "should I care about this
file" call, so an agent follows nearly every `outline` with a `def` or a `read`.

Separately, struct field comments leak into `signature`, truncated and with `//`
markers inline:

```
type Options  sig=Options struct { EnableAI bool InferencerProvider
InferencerProvider // VectorProgress, when set, receives semantic-index build
progress. A binary // upgrade re-chunks the repository and so invalidate ...
```

That is wasted tokens and unreadable.

### 3. Nothing tells an agent when its line numbers went stale

Six or more edits in one session were botched purely because line numbers shifted
under an edit: an off-by-one range, two clobbered doc comments, duplicated import
lines, and a cut that broke a file. prowl holds the AST and can return a symbol's
current span in milliseconds. The need is not better search; it is addressing
that survives the agent's own edits.

### 4. "Why does this exist" is answered with raw git

`git log -S"OverviewLimits"` and `git show fa93511` were decisive during the
session: they revealed that a set of hard caps arrived in a *"bounded
project-backed startup"* commit, and that an identical truncation bug had been
fixed once before in `graph.go`. prowl has `changed` and `wip` but no symbol
history. `git log -L <start>,<end>:<file> -s` answers this exactly and is
verified working in this repository.

### 5. prowl emits and stores secrets in cleartext

A repository containing a hardcoded credential in source:

```python
STRIPE_TOKEN = "sk_live_FAKE51H8xQ2eZvKYlo2CabcdefghijklmnopQRST"
```

`prowl-agent search "billing credentials token"` returns that line verbatim, so
the secret lands in agent context and, for a hosted agent, in a third-party API
request. The value is also stored in cleartext in `chunks.text` and in the
`fts_chunks` index inside `.prowl/index.db`.

There is no redaction anywhere in production code (only test fixtures match
`redact|secret|sanitiz`). `.env` happens to escape indexing because no language
matches it, but secrets committed in source, config modules and test fixtures do
not escape. Masking the value while keeping the identifier loses nothing: "where
is the stripe token set" still resolves.

## Requirements

- **R1** Doc comments are extracted at index time, stored on the symbol, and
  searchable as their own field, fused into existing results rather than
  replacing them.
- **R2** `outline` reports each symbol's purpose (first sentence of its doc
  comment), and `signature` never contains comment text.
- **R3** A command returns a symbol's current span plus a digest of that span, so
  a caller can detect drift without re-reading the file.
- **R4** A command returns the commits that touched a symbol's line range, newest
  first, with author, date and subject.
- **R5** Secret-shaped values are masked before they are stored, so the index
  never holds them and no output path can leak them. The surrounding identifier
  and structure survive. Redaction count is reportable.

## Constraints

Derived from this session's measurements; violating any of them regresses
something already fixed.

- **C1 No new runtime dependency and no new model.** Cross-encoder reranking was
  measured as *negative* value at 4.2-10 s per query, promoting tests and docs
  over implementation.
- **C2 Index throughput stays above 500 chunks/second.** The bundled embedder
  sustains ~650; hermes indexes 80,326 chunks in 44 s. Falling below
  reintroduces the multi-minute first index that was just removed.
- **C3 Added per-query work stays under ~100 ms.** A whole warm query is 0.85 s.
- **C4 Redaction is not a filter on output.** Output-only masking leaves the
  on-disk index a cleartext secret store.
- **C5 Any new ranking signal fuses with the existing
  `source > tests > docs > vendored` tiering, never replaces it.** Both
  cross-encoders tested inverted that tiering, which is why they lost.
- **C6 `--format toon|json|human|markdown` and the MCP surface stay in step**;
  the MCP tool-descriptor digest test pins that contract.
