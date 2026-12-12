# Global brain, durable notes, and reviewed OKF

Prowl automatically discovers Git repositories, supported linked worktrees, and
recognized manifest projects. Run a query; neither `prowl init` nor
`prowl knowledge init` is required, and no project-local `.prowl` source cache is
created. Unknown markerless folders require explicit attachment:

```sh
cd /path/to/project
prowl agent boot
prowl context search "request cancellation"
prowl brain status
prowl brain recall "request cancellation"
# Only for an otherwise unrecognized folder:
prowl brain projects attach /path/to/folder
```

Bootstrap and memory-only operations resolve identity and memory without source
indexing, a large legacy source database migration, model loading, or helpers.
The first code request indexes only the current recognized project; subsequent
code queries refresh changed source. Home, filesystem, mount, and brain-storage
roots are not implicitly projects. No drive or whole-vault scan runs.

The brain provides **self-improving observational retrieval**, not model-weight
training, autonomous source edits, accepted policy generation, or authorization
to run commands. Navigation learns source-backed locations; optional native agent
hooks add minimized corrections, outcomes, feedback, and session handoffs.

## Three distinct layers

- **Automatic observations:** private, owned OKF Markdown with source provenance,
  trust, freshness, expiry, feedback, and supersession. Bounded foreground work
  journals and folds events, consolidates eligible evidence, and retires old or
  contested observations.
- **Durable notes:** explicit user notes and the generated editable
  `project-overview.md`. Updates replace only the owned generated block,
  preserving human body/frontmatter outside it. Durable notes are not blindly
  expired, forgotten, or reconstructed by automatic learning.
- **Reviewed project knowledge:** optional accepted decisions, claims, and
  playbooks managed by `prowl knowledge`. Review is required; automatic learning
  never accepts, overwrites, or deletes project policy.

Canonical OKF Markdown is authoritative. Global FTS and model-keyed vectors are
search projections, not the notebook. Human edits to automatic generated notes
are preserved and reported as conflicts, not overwritten or served as old cached
text. Put lasting annotations in durable notes rather than generated observations.

```sh
printf '%s\n' 'Keep cancellation tied to the request context.' |
  prowl brain note put notes/cancellation.md --title "Cancellation"
prowl brain maintain
```

The overview links scoped notes with trust, freshness, and origin information; it
is editable continuity, not accepted policy or proof that a claim is correct.
Maintenance is bounded and may report more work; repeat it to continue rather
than expecting one unlimited scan.

## Managed storage and identities

The private brain home is `PROWL_BRAIN_HOME`, otherwise
`$XDG_DATA_HOME/prowl-agent/brain`, falling back to
`~/.local/share/prowl-agent/brain`. Managed directories/files use 0700/0600.

```text
<brain-home>/
  brain.db                                      # global registry, memory, minimized events
  indexes/<project-id>/<worktree-id>/
    index.db                                    # source index AND retained outputs/usage
    cache/
    logs/
  projects/<project-id>/
    settings/                                   # effective config/rules/learning.toml
    knowledge/                                  # optional reviewed OKF
    proposals/                                  # optional review inbox
  notes/projects/<project-id>/worktrees/<worktree-id>/
    learned/                                    # owned automatic OKF notes
    project-overview.md                          # durable editable overview
```

An existing explicit `.prowl` retains settings and reviewed-bundle precedence;
nested explicit workspaces are not silently replaced. Recognized linked worktrees
use the canonical primary settings unless an explicit local workspace overrides
them. Optional explicit setup remains available; automatic reads do not rewrite
config, rules, integrations, Git metadata, or `.gitignore`. Explicit setup may
add marker-owned ignore rules while preserving user-owned ignore lines.

Project and worktree IDs are stable opaque identities, not path hashes, remote
URLs, or Git history. Linked worktrees share a project ID but have separate
worktree IDs, indexes, and locks. Independent clones stay separate even with
identical remotes/content. Validated aliases and same-filesystem moves retain IDs.
Unavailable projects retain memory; a missing root does not trigger deletion or
make evidence current. For an explicit relocation, use the registered identity:

```sh
prowl brain projects --limit 20 --offset 0
prowl brain relocate /new/source/root --project '<project-id>' --worktree '<worktree-id>' --yes
```

Project listing uses stable project/worktree ordering. Follow `next_offset` while
`more` is true; bounded pages report omissions and a recovery recipe rather than
silently hiding the rest of the catalog.

Relocation refuses conflicting live copies or claimed destinations rather than
merging projects by path. The source index SQLite database is **not disposable**:
besides rebuildable source data, it retains tool outputs, usage, and other state.
Do not delete it as a cache reset. Back up canonical notes and retained state
deliberately; private notes are not automatically protected by project Git.

## Scope, references, and bounded recovery

Default recall selects the exact current worktree plus policy-eligible reusable
observations. Sharing is off per project by default. Explicit named projects
include their registered non-session worktrees, optionally narrowed with
`--worktree`; all-project recall is also explicit:

```sh
prowl brain recall "cancellation" --response-bytes 8192
prowl brain recall "cancellation" --project '<project-id>'
prowl brain recall "cancellation" --all-projects --limit 5
prowl brain recall "cancellation" --project '<project-id>' --worktree '<worktree-id>'
```

Project/worktree, session, privacy, status, and expiry predicates apply before
ranking and limits. Session handoffs require the exact current project/worktree
and a matching nonempty session (`PROWL_SESSION_ID` or `--session`); choosing
another project or all projects never widens that authority.

Use the globally qualified reference returned by recall:
`brain:v1/<project-id>/<worktree-id>/<id>`. Bare learned IDs are only legacy
owner-bound aliases, never global addresses or cross-project credentials.

```sh
prowl brain show '<qualified-ref>' --offset 0 --bytes 4096 --response-bytes 8192
```

`show` returns UTF-8-safe canonical byte windows, the complete content hash,
omissions, next offset, and a recovery recipe. Follow the returned offset; do not
infer omitted bytes from an excerpt. An explicit qualified non-session reference
can recover a note outside its checkout; session restrictions still apply.
Whole-response budgets include framing and recovery metadata. TOON is the
agent-facing default; use `--json` only for clients parsing JSON.

## Automatic lifecycle and feedback

Repeated observations of unchanged current anchors can verify source locations,
not query relevance, semantic truth, or runtime correctness. Agent assertions and
reported causes stay labeled. Failure followed by success is a sequence, not an
invented causal explanation. Freshness follows the origin checkout and hashes,
never the requesting project's unrelated source.

Expired, superseded, contested, and stale automatic records are excluded by
default; `--include-stale` is diagnostic. Negative feedback retires observations;
automatic queries, tool outcomes, and agent feedback do not clear retirement.
Helpful feedback contributes a bounded recall preference.

```sh
prowl brain feedback '<qualified-ref>' --outcome helpful
prowl brain feedback '<qualified-ref>' --outcome outdated --summary "The old anchor changed."
prowl brain maintain --max-events 64 --max-notes 32 --max-bytes 524288 --max-duration 200ms
```

Maintenance automatically consolidates only eligible evidence-backed reusable
recipes when origin sharing is explicitly enabled; every contributing origin's
current privacy still applies. It preserves provenance and never promotes a
recipe into accepted policy. Automatic events/notes have bounded retention;
durable notes are separate. `learn ingest`, `status`, `recall`, `handoff`,
`forget`, and `consolidate` remain available over the same global brain, with
event-v1 compatibility, not a second learner. See
[agent intelligence](AGENT_INTELLIGENCE.md) for event input, learning settings,
native hooks, output retention, and models.

## Temporary research and canonical lessons

Native web/search/browser/remote results may be captured automatically into a
separate bounded research store, without manual save or knowledge init. Search
snippets and external pages remain external-untrusted; they are not automatic
canonical notes or accepted policy. Code context can surface eligible cached
research separately from source citations.

Use `prowl research recall "<question>"`, `list`, and `show <ref>` for
source-free local retrieval. Show without a hash returns metadata; exact byte
recovery requires the representation's hash. Expiry and forgotten refs are not
silently replaced with a fresh page. `--no-retain` on an explicit fresh web read
does not grant access to any old cache and works without a registered project.

Research defaults to 24-hour expiry, 512 records, 32 MiB total and 2 MiB per
record. Owner/worktree and exact nonempty session never widen implicitly.
Privacy, learning settings and expiry are rechecked on every cached access and
ingress. Disabled/sensitive/excluded projects or automatic-learning-off deny
automatic capture and cached evidence, not an explicitly requested stateless
network read. Deletion remains available without exposing cached text.

`prowl research corroborate <ref> --summary <text> --evidence <json>` requires
an actual user-confirmed or test-passed observation plus current hashed local
anchors. The `--evidence` JSON uses lower snake_case field names and anchor
`content_hash` values formatted as `sha256:<hex>`. Matching anchors establish
source correspondence, not external truth or causality. Corroboration uses
canonical automatic lessons, not durable notes or policy acceptance; session
research cannot broaden to a project lesson.

`prowl research forget <ref>` removes temporary descendants and linked canonical
automatic lessons; `clear` invalidates in-flight ingress for the exact scope,
even if it was empty. `maintain` retries pending canonical purge. Content replay
barriers survive reopen. Human-edited canonical survivors and pending operations
are reported, not silently deleted. These controls do not erase screenshot
exports, separate remote caches, backups, disk snapshots or other processes'
copies. See [agent intelligence](AGENT_INTELLIGENCE.md) for network and capture
limitations.

## Privacy and opt-out

Memory is enabled and private by default; cross-project reusable sharing is off.
No source/model network request, model gateway, quota use, or helper invocation
occurs by default. Optional helper configuration, model installation, output
capture, export, and vault binding are explicit actions.

```sh
prowl brain policy
prowl brain policy --memory-enabled=false
prowl brain policy --sensitive=true
prowl brain policy --excluded=true
# Deliberate opt-in for one registered project's eligible reusable recipes:
prowl brain policy --project '<project-id>' --share-reusable=true
```

Policy flags change only explicitly selected fields. Sensitive projects disable
memory, sharing, and vault binding. Exclusions prevent automatic registration/
indexing. Disabling or excluding does not silently delete previously retained
data; explicit privacy cleanup remains available under those policies.

Set `PROWL_LEARNING=off` (also `0` or `false`) to disable automatic ingestion and
recall. Effective project `learning.toml` can also disable learning. Explicit
durable notes and reviewed policy are not automatic-learning content.
Only validated/minimized observations are journaled, not raw prompts or
transcripts. Known secret-shaped payloads are rejected before retention; this is
a heuristic, not complete data-loss prevention. Never submit credentials or
assume arbitrary tool output is safe. Native output retention is separately
opt-in with `PROWL_CAPTURE_OUTPUT=1`.

## Forget, replay barriers, and erasure limits

```sh
prowl brain forget '<qualified-ref>'
prowl brain forget --topic "obsolete recipe" --yes
prowl brain forget --all --yes
prowl brain forget --project '<project-id>' --all --all-sessions --yes
prowl brain forget --retry '<operation-id>'
```

Broad selectors (`--all`, `--topic`, `--secrets`) and `--all-sessions` require
`--yes`. Cross-project deletion also needs explicit project/all-project scope.
`--all-sessions` is owner-confirmed deletion authority, not recall/export access
to other sessions. Forget deletes only owned automatic notes, never durable
notes, user Markdown, or accepted policy.

Forget hides selected content and installs non-content replay barriers before
purging canonical automatic notes, projections/vectors, raw event payloads,
pending writes, and consolidated descendants. Old producer retries, new event
IDs on a forgotten topic, pending recovery, and legacy reimport cannot silently
resurrect it. Explicit owner re-enablement is separate from agent feedback:

```sh
prowl brain reenable '<qualified-ref>' --generation '<barrier-generation>' --yes --file /path/to/new-owner-instruction.json
```

The instruction is a new event-v1 owner action; the generation comes from the
forget result. Re-enablement returns a new admission for explicitly opted-in
producer continuation:

```sh
prowl learn ingest --admission '<new-admission>' < /path/to/new-events.jsonl
```

Use new event identities and stable `producer_id`, `epoch`, and `event_id` fields.
Neither `origin=user` nor replaying old events grants admission. Native hooks do
not automatically inherit the token; old events remain blocked.

Inspect `Preserved`, purge state, and operation ID. Edited/conflicting automatic
files and edited/unsafe/unavailable legacy copies are preserved and reported,
not claimed erased. Active SQLite readers can block final WAL truncation;
retry the operation after those readers close. An incomplete purge remains
incomplete even though recall is already blocked. Complete application-owned
cleanup does not erase backups, filesystem snapshots, exported copies, SSD
remanence, or data held by open readers/other processes.

## Explicit export and optional Obsidian binding

```sh
prowl brain export /path/to/empty-export '<qualified-ref>' --project '<project-id>'
prowl brain export /path/to/another-export --project '<project-id>' --all
prowl brain vault status --project '<project-id>' --worktree '<worktree-id>'
prowl brain vault preview /path/to/vault/Prowl/project --project '<project-id>' --worktree '<worktree-id>'
prowl brain vault bind /path/to/vault/Prowl/project --project '<project-id>' --worktree '<worktree-id>' --yes
prowl brain vault unbind --project '<project-id>' --worktree '<worktree-id>' --yes
```

Export requires explicit owner project selection and refs or `--all`; it includes
only selected owned notes, not arbitrary bundle files, transcripts, or unrelated
Markdown. Use an absent/empty dedicated destination; collisions are refused.
Exports are snapshots outside subsequent forget guarantees.

Obsidian is optional. Preview/bind require an explicit project and worktree and a
dedicated destination subtree; review collisions before binding. Binding transfers
the single canonical editable notebook location, with recoverable moves, rather
than creating divergent mirrors. Unbind transfers it back to managed storage.
No `.obsidian` settings or unrelated vault content are scanned or changed.
Vault sync/plugins/backups may copy private data elsewhere; binding explicitly
crosses that device/backup boundary.

## Upgrade and legacy migration

Restart existing Prowl MCP/LSP/embedded processes after upgrading; do not keep old
writers using legacy state while new processes use the managed catalog.
Legacy registry entries, including unavailable projects, are retained. Source
migration snapshots committed WAL and all retained SQLite tables, preserving
unexpired output handles and their original expiry, usage, proposal state,
settings, rules, learning config, accepted knowledge, and notes. Old canonical
bytes are not wholesale removed; no silent data deletion occurs.

Legacy automatic notes import in bounded resumable work with stable owner-bound
IDs, counts, sessions, and expiry. Conflicting/edited originals remain preserved;
maintenance can continue incomplete imports. Historical scope aliases permit
authorized old output/note recovery, not clone merging or foreign ownership.
Malformed/future schemas, changed source identity, and conflicting destinations
fail closed. Interrupted migration is retryable, not a reason to delete either
database. Keep backups until migration and retained-output recovery are complete.


## Optional: initialize a reviewed bundle

```bash
prowl knowledge init
prowl knowledge list
```

This command creates the reviewed bundle scaffold, not the automatic memory
engine. Run it only when you want to curate accepted project knowledge. The
following OKF authoring, proposal, acceptance, and lint commands concern that
reviewed layer; they are not prerequisites for automatic learning.

A concept is an OKF v0.1 Markdown file:

```markdown
---
type: Decision
title: Keep accepted knowledge in Markdown
resource: file://docs/architecture/storage.md
tags: [architecture, storage]
timestamp: 2026-07-23T00:00:00Z
prowl:
  id: decision-storage
  status: accepted
  confidence: verified
  anchors:
    - path: internal/store/store.go
      line_start: 28
      line_end: 72
      content_hash: sha256:...
---

Canonical accepted reasoning belongs in Markdown, not a search projection.
```

Unknown OKF types, top-level fields, nested `prowl:` fields, and YAML scalar types are retained. `index.md` and `log.md` may omit `type`. Missing indexes and broken links are lint findings rather than import failures.

## Review proposals

Proposal ingestion is deterministic and requires no model:

```bash
prowl knowledge propose \
  --file /tmp/candidate.md \
  --target decisions/storage.md \
  --author codex

prowl knowledge accept <proposal-id>
# or
prowl knowledge reject <proposal-id>
```

`propose` validates the candidate and prints a deterministic diff without modifying accepted knowledge. `accept` prints the same diff, writes atomically, appends `log.md`, refreshes the marker-owned index, and only then marks the proposal accepted. Destination collisions are refused. A failed later write restores the prior accepted document, index, and log.

Instead of authoring the OKF file, pass the fields and prowl assembles it:

```bash
prowl knowledge propose \
  --type Claim \
  --title "Foo guards empty input" \
  --body "Foo returns early when input is empty." \
  --anchor internal/foo/foo.go#Foo \
  --target claims/foo.md
```

`--anchor` takes `path#symbol` (tracks the symbol) or `path:start-end`. The same
fields are available on the `propose_knowledge_change` MCP tool. A candidate that
puts a prowl field (`anchors`, `status`, `confidence`, `related`, `valid_from`,
`valid_to`) at the top level instead of under `prowl:` is rejected rather than
silently ignored.

## Inspect and validate

```bash
prowl knowledge show decision-storage
prowl knowledge show decisions/storage.md
prowl knowledge lint
prowl knowledge export ./knowledge-export
```

Every command that returns structured records supports `--json`.

Lint findings use stable namespaced codes and include:

- `knowledge.invalid_document`
- `knowledge.duplicate_id`
- `knowledge.contradiction`
- `knowledge.orphan`
- `knowledge.broken_link`
- `knowledge.invalid_resource`
- `knowledge.invalid_temporal_range`
- `knowledge.stale_anchor`
- `knowledge.moved_anchor`
- `knowledge.missing_anchor`
- `knowledge.invalid_anchor`
- `knowledge.missing_evidence`

A source anchor pins a claim to code in one of two ways:

- **Line range** (`line_start`/`line_end`, 1-based inclusive). A line inserted
  above the region shifts it, but the anchored lines are still found by content
  and reported as `moved_anchor` with the range they occupy now, not as stale
  evidence. `stale_anchor` is reserved for the case that actually matters: the
  anchored lines themselves changed.
- **Symbol** (`symbol: <name>`). The symbol's range is re-resolved from the index
  on each `propose` and `lint`. The anchor follows the symbol when lines move
  above it and goes stale only when the symbol's body changes. If the symbol name
  stops resolving but its body is untouched -- a rename -- the anchor is still
  recovered by content and reported as `moved_anchor`.

Anchor hashes are SHA-256 over the region; CRLF and LF normalize to LF, and the
final newline does not affect the digest. Omit `content_hash` in a candidate and
`propose` computes it from the current source. An unreadable path or an
unresolved symbol is reported by lint.

`prowl knowledge lint --repair` rewrites the line range of every anchor
reported as `moved_anchor`, then reports what remains. Only the coordinates
change: the stored `content_hash` still describes the same lines, so a repaired
anchor stays verifiable rather than merely silenced. Genuinely changed, missing,
and invalid anchors are never touched by `--repair`; they need a human decision
about whether the claim still holds.

Relocation searches outward from the recorded position and takes the nearest
match, so a region that legitimately repeats in a file (boilerplate, table rows)
resolves to one deterministic answer. The search is bounded, so a pathological
large-region-in-large-file case reports `stale_anchor` rather than stalling a
lint pass.

## Migration safety

Opening an older on-disk index creates a self-contained SQLite backup using `VACUUM INTO` before applying the transactional migration. Future schema versions are refused without modification. `store.RestoreBackup` replaces a closed database and retains the previous database as `index.db.restore-previous` for reversal.

These safeguards protect retained SQLite state as well as derived source data.
Managed legacy migration additionally preserves committed WAL, historical scopes,
and all retained tables as described above. Reviewed knowledge remains canonical
Markdown and can be tracked in Git. Automatic/durable private notes need their
own deliberate backups; exports and backups are outside later forget guarantees.
Do not export or commit learned notes unintentionally.
