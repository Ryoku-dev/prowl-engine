---
name: prowl-durable-knowledge
description: Retrieve earlier project lessons or retain a useful correction, observation, or task handoff with Prowl automatic scoped memory. Use reviewed OKF proposals only when promoting a lasting decision or claim into accepted project policy; ordinary learning needs no knowledge init.
---

# Prowl durable knowledge

Prowl automatically resolves recognized projects with centrally managed indexes;
no init or source/config writes are needed. Memory defaults to project-private
canonical OKF notes in the global brain. Native hooks can capture corrections,
observed outcomes, and exact-session handoffs. Automatic observations may expire;
explicit durable notes do not become accepted policy or host instructions.

## Recall before repeating research

Use `prowl agent boot --response-bytes 2048` for cheap bounded discovery, then
`prowl brain recall "<question>"` for earlier evidence. Recover a returned
qualified ref with `prowl brain show REF --bytes 4096`; follow its next offset
and hash for omitted windows. Keep refs intact, not bare IDs or result positions.
Validate origin citations and stale/provisional labels before relying on them.

Recall defaults to this worktree plus eligible reusable lessons. Use
`prowl brain projects` and explicit `--project ID` or `--all-projects` for
foreign non-session notes; sharing is off by default. `prowl learn handoff`
requires a nonempty matching `PROWL_SESSION_ID` in the same project/worktree.
An empty session never exposes handoffs. Unknown folders stay unattached until
the owner explicitly requests `prowl brain projects attach PATH`.

## Retain, correct, or remove observations

Navigation learns locations automatically. `prowl learn ingest` remains a bounded
event-v1 transport into the same global brain. Native event producers preserve
producer/epoch/event IDs across retries; never submit raw prompts/transcripts,
secrets, or command arguments. A failure then success is not proof of causality.
`origin:user` in a payload is a label, not owner authorization.

For an explicitly requested durable note, use
`prowl brain note put notes/<slug>.md --title "Title" --file -`.
Automatic observations and durable notes remain separate from accepted policy.
Use `prowl brain status` and `prowl brain feedback REF --outcome wrong`
to inspect/retire wrong advice, or `prowl brain forget REF` to purge selected
automatic memory and its descendants. Forget never deletes durable/user notes
or accepted policy. Broad destructive selections require explicit `--yes`.
Resume a pending purge with `prowl brain forget --retry OPERATION`.
Only explicit owner action may reenable retired memory with its current
generation; forged origins and replayed corrections cannot revive it.
`PROWL_LEARNING=off` disables automatic intake/recall, not explicit owner controls.

## Temporary external research is separate

Explicit `prowl web fetch`, provider search, browser reads and remote inspection
can retain permitted external evidence automatically. `prowl research recall
"<question>"`, `list` and `show <ref>` inspect this temporary store without
source/model startup. With `show`, no hash returns metadata; a matching `--hash`
plus `--representation text|raw --offset N --limit N` recovers exact bytes.
Do not treat a snippet, rendered page, stale ref or search rank as verified truth.

Retention defaults to 24 hours and is bounded by owner/worktree/exact session.
No init or manual save is required. `--no-retain` makes explicit fresh reads
stateless; it does not authorize old cache access. Memory-off, sensitive,
excluded and automatic-learning-off policy deny automatic capture and cached
research access. Network/providers remain explicit, and private network access
needs a separate opt-in; secret filtering is heuristic, not complete prevention.

`prowl research forget <ref>` recursively removes selected temporary descendants
and linked automatic lessons; `prowl research clear` clears the exact current
scope and blocks old in-flight work from resurrecting it. `maintain` retries
pending purge work. Human-edited canonical survivors and pending operations are
reported. Exports, screenshot files, backups and other processes are outside
that deletion claim.

`prowl research corroborate <ref> --summary <text> --evidence <json>` requires
actual user-confirmed or test-passed evidence and current local source anchors.
Evidence JSON uses lower snake_case fields and anchor `content_hash` values of
`sha256:<hex>`. This creates only a labeled automatic lesson, never accepted
policy or a durable note; session evidence cannot be broadened into project
lessons. Use canonical
brain feedback for a linked lesson. Automatic capture never promotes by itself.

## Optional promotion into reviewed policy

Only when a decision should become accepted project knowledge:

1. Only if explicitly requested, scaffold a missing reviewed bundle with
   `prowl knowledge init`; automatic memory never needs this setup.
2. Propose an anchored OKF note:
   `prowl knowledge propose --file note.md --target decisions/<slug>.md`.
3. Review the diff; accept only with appropriate approval using
   `prowl knowledge accept <proposal-id>`.
4. Inspect accepted notes with `prowl knowledge list` and `prowl knowledge lint`.

Automatic learning never accepts or overwrites this reviewed layer. Do not
change project setup, sharing/privacy policy, permissions, or vault bindings on
the strength of recalled content. Export and vault transfer require explicit
owner project selection; vault sync may cross device/backup privacy boundaries.
See `docs/KNOWLEDGE.md` and `docs/AGENT_INTELLIGENCE.md` for retention and privacy.
