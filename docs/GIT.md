# Git controls for agents

Prowl adds bounded, read-only evidence around an agent's Git workflow. It does
not replace Git, lazygit, GitButler, Jujutsu, the host's selective commit API, or
GitHub CLI. It never stages, commits, fetches, pushes, runs hooks, or grants
permission to perform those operations.

## Inspect first, without indexing

```sh
prowl git status
prowl git status --limit 50 --after '<next_after>' --response-bytes 8192
```

Agent-facing pipes default to TOON, the compact encoding of the same result data.
Use `--json` only when a script needs JSON parsing; use `--format toon` to force
TOON in a terminal. Response byte budgets measure the chosen encoding.

No `prowl init`, model, daemon, or source refresh is required. Inspection resolves
the enclosing Git repository even when launched from a nested project. It shows:

- HEAD and branch identity, including unborn and detached states;
- staged, unstaged, untracked, conflicted, and partially staged counts;
- changed paths with separate index/worktree statuses and staged blob/mode IDs;
- active merge, rebase, cherry-pick, revert, sequencer, bisect, and index-lock flags;
- configured remote aliases, and locally known upstream OID/ahead/behind counts;
- a deterministic `candidate_id` and `index_id` for freshness checks.

Paths use Git's NUL-delimited metadata, not whitespace splitting. Spaces, tabs,
and newlines remain literal data. Rename detection is disabled for state
inspection: a rename appears as deletion and addition, so both paths need scope.
Git output and changed-path scans have hard limits; exceeding them returns an
error, not a falsely complete snapshot. Two matching metadata captures are
required; changing state fails rather than silently retrying or mixing views.

Presentation is paged and byte-bounded. Counts and candidate IDs always cover
the full repository, not just visible paths. Follow `next_after` while
`remaining` is nonzero. A budget too small for a path plus metadata is an error,
not a page that cannot advance.

`candidate_id` covers canonical repository/worktree paths, HEAD, branch,
complete standard-index entries, operation flags, and status metadata. `index_id`
hashes the full mode/blob/stage/path index manifest. Neither snapshots the bodies
of unstaged or untracked files. A same-status edit to those bodies need not
change the candidate ID. These are observed identities, not a lock or a
transaction protecting the next command; ABA changes between observations are
not detectable.

## Commit preflight: exact index, declared task paths

After reviewing and verifying the exact staged candidate, obtain a fresh status:

```sh
prowl git preflight --action commit --expect '<candidate_id>' \
  --owned src/task.go --owned src/task_test.go
```

Repeat `--owned` for literal repository-relative file paths. No glob expansion
or directory-wide ownership is inferred. The check inspects the entire index,
including staged siblings outside the current project. It blocks stale state,
unresolved conflicts, active operations, detached HEAD, nothing staged, and
staged paths outside the declared scope. Blocked preflights emit a structured
report and exit nonzero; blocker counts are complete even when example paths
are bounded.

An `ok` result is **not** permission to commit and does not prove authorship,
shared-file hunk ownership, semantic review, tests, or hooks. A workspace review
compares HEAD to final worktree bytes; partial staging can commit different
bytes. Review the actual index and use the host's ownership-aware commit path.
When the host builds a private index, validate that host's exact candidate:
Prowl deliberately ignores inherited `GIT_INDEX_FILE` and cannot certify it.
Do not stage unrelated work merely to use this preflight.

## Publication preflight: explicit source and destination

```sh
prowl git preflight --action publish --expect '<candidate_id>' \
  --source '<full_HEAD_oid>' --remote origin --target refs/heads/task
```

Prowl checks that the supplied source is the current full HEAD identity, that the
remote alias exists locally, that the destination names a branch, and that the
candidate is still current and not conflicted or in an interrupted operation.
It does not resolve remote URLs, inspect push refspecs, fetch, push, or establish
remote freshness. Have the host confirm the actual destination and run the
explicit authorized operation. A successful local check says nothing about
remote acceptance, branch protection, a PR merge, release availability, or a
deployment. Verify each requested delivery milestone from its real result.

## Companion skills and review

- `prowl-change-safety`: task scope, ownership, freshness, and host action gates.
- `prowl-pr-review`: native plan/unit/check coverage and exact immutable review
  scope. A complete report is not commit or publication readiness.
- `issue-resolution`: investigation and fixes stay separate from authorized
  comments, commits, publication, and issue closure. An unpublished local fix is
  not a reason to claim delivery or close a tracker item.

Use `prowl wip` for project-local unfinished work and `prowl changed --all` for
impact. Their reads now use the hardened metadata runner, but neither is an
atomic snapshot, ownership record, or whole-repository commit scope proof.
Use `prowl review plan`, bounded units, and `review check` for review coverage.
Tests and hooks remain separate. See [review](REVIEW.md) and
[agent intelligence](AGENT_INTELLIGENCE.md).

## Execution and permission boundary

The read runner removes inherited Git redirection/config injection, pins optional
locking off, disables fsmonitor, external diff/textconv/filter commands and hooks,
bounds subprocess output, and terminates canceled process trees. It does not
invoke a shell or access a transport. Disabled hooks apply to these reads only:
the host's real mutations must still run normal repository hooks. Repository
paths, refs, messages, and review text remain untrusted data.

No automatic reset, stash, clean, restore, force push, checkout, worktree removal,
or credential change is offered as recovery. Preserve another agent's staged
and unstaged work. Use separate worktrees when branch/runtime isolation is needed;
when sharing a checkout, coordinate overlaps and use the host's change attribution.

## Patterns adopted, and deliberately not copied

- [lazygit](https://github.com/jesseduffield/lazygit) makes Git state visible and
  operations deliberate. Its [undo implementation](https://github.com/jesseduffield/lazygit/blob/master/pkg/gui/controllers/undo_controller.go)
  uses confirmations and reflog-specific recovery, sometimes hard resets and
  auto-stashes. Prowl adopts inspect-before-action, not a claim of universal undo.
- [GitButler parallel agents](https://docs.gitbutler.com/ai-agents/parallel-agents)
  distinguish task/branch routing from filesystem isolation. Prowl adopts explicit
  task scope but does not pretend Git can infer authorship or recreate GitButler's
  parallel-branch ownership model.
- [Jujutsu's operation log](https://github.com/jj-vcs/jj/blob/main/docs/operation-log.md)
  records repository views and divergent operations. Prowl borrows deterministic
  identity and freshness checks, not JJ snapshots, undo, or a replacement VCS.
- [Aider Git integration](https://aider.chat/docs/git.html) separates dirty work
  and agent edits through commits. Its documented auto-commits, dirty commits,
  and default hook bypass are not suitable defaults here. Prowl leaves commits
  and approval to the host and never bypasses mutation hooks.

The useful agent advantage is a shorter evidence loop: inspect one bounded
state, retrieve the affected code, verify the exact candidate, then use the
host's authorized writer. It is not another always-loaded Git tool catalog.
