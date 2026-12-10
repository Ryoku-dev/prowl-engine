# Native Large-Change Review Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Add a model-agnostic native review workflow that deterministically decomposes changes, requires structured review above 300 changed text lines, supplies bounded graph-aware context, validates complete review coverage, and proves review quality improves before mandatory routing is enabled.

**Architecture:** A new `internal/review` domain captures an immutable Git scope, maps whole hunks to symbols, groups files into dependency-aware cohorts/layers, persists content-addressed plans, serves bounded review units, and validates canonical reports. `internal/application` assembles the service and `internal/cli` exposes `review plan`, `review unit`, and `review check`; the portable skill delegates semantic judgment to the host coding agent. A separate `internal/revieweval` control/treatment harness freezes scoring and blocks routing/action cutover until held-out gates pass.

**Tech Stack:** Go 1.26.4, Cobra, SQLite/FTS5 via the existing store/index packages, Tree-sitter extractors, existing TOON formatter, Git CLI with a sanitized environment, `os.Root`, `golang.org/x/sys`, GitHub Actions YAML, Markdown agent skills.

**Spec:** `docs/REVIEW.md`

## Global Constraints

- Structured review is mandatory exactly when `raw_additions + raw_deletions > 300`; 300 is direct mode and 301 is structured mode.
- `mode` is `direct|structured`; `structured_required` is a separate boolean. `--structured` may force structured mode below 301 and no flag may downgrade above it.
- Unified hunks are indivisible. Primary units never cross a cohort/layer. A hunk over 400 lines but at most 16 MiB remains one `oversized_atomic` primary unit; only a one-hunk mandatory object over 16 MiB becomes `unreviewable_large_text` and an integration/gap target.
- Raw canonical hunk payload is capped at 128 MiB over at most 100,000 paths; exact untracked accounting is capped at 64 MiB per file and 512 MiB per plan and must fail rather than estimate.
- Support Git SHA-1 and SHA-256 object formats. Require one unique merge base. Reject merge-commit `--commit` scopes.
- Treat every Git-sourced byte, including base-side guidance, as untrusted evidence. Only installed host instructions and operator-accepted local Prowl knowledge are trusted.
- Never run project code, checkout filters, hooks, textconv, external diff, credential helpers, lazy object fetches, or remote helpers.
- Preserve exact bytes as padded base64 in JSON/TOON. Human previews are explicitly non-canonical.
- No new network service, model provider, automatic fixes, LSP surface, or permanent MCP core tool.
- Do not enable generated/sticky >300 routing or the GitHub action cutover until the frozen held-out scorer passes every gate in `docs/REVIEW.md`.
- Use existing dependencies and the standard library; add no Go module dependency.
- Run package tests with `CGO_ENABLED=1` and `-tags sqlite_fts5`.
- Committed prose and commit messages use plain ASCII punctuation and contain no authorship trailers.

---

## File Structure

### Core review domain

- Create `internal/review/model.go`: stable v1 enums and JSON models for scope, capture, plan, unit, report, receipts, and checker result.
- Create `internal/review/identity.go`: `FramedFieldsV1`, object/workspace identities, full digests, public IDs, collision checks, and canonical identity projections.
- Create `internal/review/git.go`: sanitized/cancellable/bounded Git runner and dynamic filter-driver neutralization.
- Create `internal/review/scope.go`: workspace/commit/range resolution and SHA-1/SHA-256 identity rules.
- Create `internal/review/diff.go`: `ThresholdTextV1`, attribute-free per-file diff execution, unified patch parsing, exact line accounting, and canonical raw records.
- Create `internal/review/capture.go`: tracked/untracked enumeration, rooted no-follow reads, verified workspace capture transaction, and committed blob capture.
- Create `internal/review/snapshot.go`: tree/blob materialization, private structural index, and immutable base/head path resolution.
- Create `internal/review/persist.go`: Git-common-dir review state, locks, atomic manifests, collision checks, retention, and stale detection.
- Create `internal/review/symbols.go`: base/head extraction and whole-hunk symbol mapping.
- Create `internal/review/cohorts.go`: roles, attention signals, cluster relations, SCC/layers, bounded primary units, and required audit targets.
- Create `internal/review/plan.go`: orchestration from scope/capture/view to an immutable plan.
- Create `internal/review/unit.go`: exact mandatory unit serialization and bounded context candidate packing.
- Create `internal/review/check.go`: direct/structured report validation, location resolution, recommendation consistency, and check status.
- Create `internal/review/model_test.go`, `identity_test.go`, `git_test.go`, `scope_test.go`, `diff_test.go`, `capture_test.go`, `snapshot_test.go`, `persist_test.go`, `symbols_test.go`, `cohorts_test.go`, `plan_test.go`, `service_test.go`, `unit_test.go`, and `check_test.go`.

### Existing service and CLI surfaces

- Modify `internal/boundedio/boundedio.go`, `open_unix.go`, and `open_other.go`; create `open_windows.go` and change `open_other.go` build tags to exclude Windows.
- Modify `internal/application/project.go` and `internal/application/project_test.go` to assemble `*review.Service` after query/context/knowledge services.
- Create `internal/cli/review.go`, `internal/cli/review_test.go`, and `internal/cli/review_e2e_test.go`.
- Modify `internal/cli/cli.go`, `internal/cli/agentcommands_test.go`, and `cmd/prowl-agent/main.go`.

### Agent adoption and provider projection

- Create `internal/capability/builtin/review-large-change.yaml`.
- Create `skills/prowl-pr-review/SKILL.md`.
- Create `skills/native/claude/commands/review.md`.
- Modify `skills/native/claude/.claude-plugin/plugin.json`, `skills/skills_test.go`, `internal/setup/service.go`, and setup/CLI integration tests.
- Modify `.github/actions/prowl-review/action.yml` and `.github/workflows/prowl-review.yml` only after the held-out gate passes.

### Behavioral proof

- Create `internal/agenttrial/runner.go` and `runner_test.go`; migrate `internal/agenteval/eval.go` and `eval_test.go` to the shared client launcher without changing existing reports.
- Create `internal/revieweval/model.go`, `manifest.go`, `run.go`, `score.go`, `matching.go`, `bootstrap.go`, `metamorphic.go`, plus `model_test.go`, `manifest_test.go`, `run_test.go`, `score_test.go`, `matching_test.go`, `bootstrap_test.go`, and `metamorphic_test.go`.
- Create `cmd/review-eval/main.go` and `cmd/review-eval-prep/main.go`.
- Create `testdata/review-eval/sources.json`, `tuning.json`, `held_out.json`, and `scoring.json` during corpus preparation.
- Keep downloaded repositories, raw model streams, adjudication packets, and reports under ignored `.review-eval-cache/` and a caller-selected local artifact directory.

### Permanent documentation

- Modify `README.md`, `docs/ARCHITECTURE.md`, and `CHANGELOG.md` after held-out proof. Treat approved `docs/REVIEW.md` as immutable unless a separately approved design revision occurs before implementation is refrozen and re-evaluated.

---

### Task 1: Lock Stable Review Models and Identity Primitives

**Files:**
- Create: `internal/review/model.go`
- Create: `internal/review/identity.go`
- Test: `internal/review/model_test.go`
- Test: `internal/review/identity_test.go`

**Interfaces:**
- Produces: `PlanRequest`, `Scope`, `Capture`, `Plan`, `Unit`, `Report`, `CheckResult`, `Digest`, `SideIdentity`, `Frame`, and all v1 constants used by every later task.
- Consumes: standard library only.

- [ ] **Step 1: Write failing threshold and enum tests**

```go
func TestModeForChurnBoundary(t *testing.T) {
    tests := []struct {
        churn int
        force bool
        mode Mode
        required bool
    }{
        {300, false, ModeDirect, false},
        {301, false, ModeStructured, true},
        {12, true, ModeStructured, false},
    }
    for _, tt := range tests {
        mode, required := ModeForChurn(tt.churn, tt.force)
        if mode != tt.mode || required != tt.required {
            t.Fatalf("churn=%d force=%v: (%q,%v)", tt.churn, tt.force, mode, required)
        }
    }
}

func TestReportFindingRequiresCauseAndLocation(t *testing.T) {
    finding := Finding{ID: "f_1", Summary: "broken contract"}
    if err := finding.Validate(); err == nil {
        t.Fatal("finding without cause/location accepted")
    }
}
```

- [ ] **Step 2: Run the model tests and observe the missing API failure**

Run: `CGO_ENABLED=1 go test -tags sqlite_fts5 ./internal/review -run 'TestModeForChurnBoundary|TestReportFindingRequiresCauseAndLocation'`

Expected: FAIL because `ModeForChurn`, `Finding`, and `Validate` do not exist.

- [ ] **Step 3: Add the stable enums and JSON models**

Implement the actual public domain names in `model.go`:

```go
const (
    PlanSchemaV1 = "review.plan.v1"
    UnitSchemaV1 = "review.unit.v1"
    ReportSchemaV1 = "review.report.v1"
    EvalOutputSchemaV1 = "review.eval-output.v1"
    StructuredThresholdV1 = 300
    MaxUnitChangedLinesV1 = 400
    MaxUnitMandatoryJSONBytesV1 = 16 << 20
    MaxCanonicalPatchBytesV1 = 128 << 20
    MaxChangedPathsV1 = 100_000
    MaxUntrackedFileBytesV1 = 64 << 20
    MaxUntrackedTotalBytesV1 = 512 << 20
)

type Mode string
const (
    ModeDirect Mode = "direct"
    ModeStructured Mode = "structured"
)

type ScopeKind string
const (
    ScopeWorkspace ScopeKind = "workspace"
    ScopeCommit ScopeKind = "commit"
    ScopeRange ScopeKind = "range"
)

type PlanRequest struct {
    Commit string
    Base string
    Head string
    ForceStructured bool
}

type Cause struct {
    Kind string `json:"kind"`
    ID string `json:"id"`
}

type Location struct {
    Kind string `json:"kind"`
    Path string `json:"path"`
    Side string `json:"side"`
    ContentHash string `json:"content_hash,omitempty"`
    Identity *SideIdentity `json:"identity,omitempty"`
    Mode uint32 `json:"mode,omitempty"`
    EntryType string `json:"entry_type,omitempty"`
    Start int `json:"start,omitempty"`
    End int `json:"end,omitempty"`
}
```

Define the remaining structs with explicit non-omitempty fields wherever the spec requires exact machine accounting. Implement `Validate` methods for request, finding, receipt, report, and check status.

- [ ] **Step 4: Write failing framing and collision-vector tests**

```go
func TestFramedFieldsV1Vector(t *testing.T) {
    got := Frame(Field{Name: "a", Value: []byte{0x01}}, Field{Name: "bb", Value: []byte("x")})
    wantHex := "00016100000000000000010100026262000000000000000178"
    if hex.EncodeToString(got) != wantHex { t.Fatalf("%x", got) }
}

func TestHunkIDIncludesOwningPath(t *testing.T) {
    scope := sha256.Sum256([]byte("scope"))
    hunk := RawHunk{Ordinal: 0, OldStart: 1, NewStart: 1, Payload: []byte("+x\n")}
    a := HunkID(scope, sha256.Sum256([]byte("a.go")), hunk)
    b := HunkID(scope, sha256.Sum256([]byte("b.go")), hunk)
    if a.Public == b.Public { t.Fatal("same edit in different files collided") }
}
```

- [ ] **Step 5: Implement `FramedFieldsV1` and content-qualified IDs**

```go
type Digest [32]byte
type Field struct { Name string; Value []byte }
type StableID struct { Public string; Full Digest }

func Frame(fields ...Field) []byte
func FrameList(items ...[]byte) []byte
func PublicID(prefix string, full Digest, publicBytes int) StableID
func PathID(scope Digest, record RawPathRecord) StableID
func HunkID(scope Digest, path Digest, hunk RawHunk) StableID
func UnitID(kind string, hunks []StableID) StableID
```

Use big-endian fixed widths and reject non-ASCII field names. Add fixed byte/digest/public-ID vectors for `WorkspaceTreeV1`, `ScopeIdentityV1`, `CanonicalPatchV1`, `ReviewPlanIdentityV1`, SHA-1/SHA-256 side identities, hunkless paths, path-qualified hunks, semantic targets, cohorts, and layers.

- [ ] **Step 6: Run the complete identity package tests**

Run: `CGO_ENABLED=1 go test -tags sqlite_fts5 ./internal/review -run 'Test(Mode|Report|Framed|Identity|HunkID|PublicID)'`

Expected: PASS.

- [ ] **Step 7: Commit the stable domain contract**

```bash
git add internal/review/model.go internal/review/model_test.go internal/review/identity.go internal/review/identity_test.go
git commit -m "feat(review): define stable review models"
```

### Task 2: Add Rooted No-Follow Reads and a Sanitized Git Runner

**Files:**
- Modify: `internal/boundedio/boundedio.go`
- Modify: `internal/boundedio/open_unix.go`
- Modify: `internal/boundedio/open_other.go`
- Create: `internal/boundedio/open_windows.go`
- Test: `internal/boundedio/boundedio_test.go`
- Create: `internal/review/git.go`
- Test: `internal/review/git_test.go`

**Interfaces:**
- Produces: `boundedio.OpenRegularNoFollow`, `boundedio.ReadlinkNoFollow`, `GitRunner`, and `ExecGit`.
- Consumes: `PlanRequest` constants from Task 1.

- [ ] **Step 1: Write rooted path rejection tests**

```go
func TestOpenRegularNoFollowRejectsEverySymlinkComponent(t *testing.T) {
    rootDir := t.TempDir()
    outside := t.TempDir()
    os.WriteFile(filepath.Join(outside, "secret"), []byte("secret"), 0o600)
    os.Symlink(outside, filepath.Join(rootDir, "link"))
    root, _ := os.OpenRoot(rootDir)
    defer root.Close()
    if _, err := OpenRegularNoFollow(root, "link/secret"); !errors.Is(err, ErrSymlink) {
        t.Fatalf("err=%v", err)
    }
}

func TestReadlinkNoFollowDoesNotOpenTarget(t *testing.T) {
    rootDir := t.TempDir()
    os.Symlink("missing-target", filepath.Join(rootDir, "link"))
    root, _ := os.OpenRoot(rootDir)
    defer root.Close()
    got, err := ReadlinkNoFollow(root, "link")
    if err != nil || got != "missing-target" { t.Fatalf("%q %v", got, err) }
}
```

- [ ] **Step 2: Run and confirm the no-follow APIs are missing**

Run: `go test ./internal/boundedio -run 'Test(OpenRegularNoFollow|ReadlinkNoFollow)'`

Expected: FAIL with undefined functions/errors.

- [ ] **Step 3: Implement stable component checks and descriptor verification**

Add:

```go
var ErrSymlink = errors.New("bounded input traverses symbolic link")
var ErrChangedIdentity = errors.New("bounded input identity changed")

func OpenRegularNoFollow(root *os.Root, name string) (*os.File, error)
func ReadlinkNoFollow(root *os.Root, name string) (string, error)
```

Implement descriptor-relative component walking rather than a check-then-open path. On Unix retain each parent directory descriptor and open the next component with `openat` plus `O_DIRECTORY|O_NOFOLLOW|O_CLOEXEC`, then open/fstat the final entry with `O_NOFOLLOW`; add an intermediate-directory swap race test. On Windows use parent-handle-relative `NtCreateFile` with reparse-point blocking and verify file identity; `open_other.go` returns a typed unsupported error on platforms without a guarantee. Never fall back to ordinary path open.

- [ ] **Step 4: Write hostile Git-helper tests**

Create marker scripts for `diff.external`, textconv, fsmonitor, clean/smudge/process filters, pager, credential helper, hooks, promisor remote, and `ext::` transport. Use a repository-local config and assert no marker exists after `ExecGit.Output` for raw status, object reads, and per-file diff. Also set `diff.algorithm=minimal`, `diff.indentHeuristic=true`, `diff.interHunkContext=99`, and `diff.renameLimit=1`; compare canonical output with the clean repository.

Also force context timeout/cancellation, stdout overflow, stderr overflow, and a child that ignores SIGTERM; assert the whole process group is killed and waited. Feed malformed NUL raw status, unified diff, and `cat-file --batch` output through fake runners and require typed parse errors rather than partial records.

- [ ] **Step 5: Implement the runner contract**

```go
type GitRunner interface {
    Output(ctx context.Context, root string, limit int64, args ...string) ([]byte, error)
    Pipe(ctx context.Context, root string, stdin io.Reader, stdout io.Writer, args ...string) error
}

type ExecGit struct {
    Binary string
    Timeout time.Duration
    HooksDir string
    MaxStderr int64
}
```

Before launching Git, build an allowlisted environment: remove inherited `GIT_CONFIG_COUNT`, `GIT_CONFIG_KEY_*`, `GIT_CONFIG_VALUE_*`, `GIT_CONFIG_PARAMETERS`, `GIT_DIR`, `GIT_WORK_TREE`, `GIT_INDEX_FILE`, `GIT_OBJECT_DIRECTORY`, alternates, askpass, SSH, proxy, and protocol override variables; then set `GIT_CONFIG_NOSYSTEM=1`, `GIT_CONFIG_GLOBAL=os.DevNull`, `GIT_TERMINAL_PROMPT=0`, `GIT_PAGER=cat`, `PAGER=cat`, `GIT_OPTIONAL_LOCKS=0`, and `GIT_NO_LAZY_FETCH=1`. Pass exact `-c` overrides for `protocol.allow=never`, `protocol.ext.allow=never`, empty credential helpers, `core.fsmonitor=false`, empty `core.hooksPath`, color/pager/external-diff/textconv controls, fixed diff/rename controls, and every discovered `filter.<name>.*` key. Bound stdout/stderr, kill and wait on overflow/cancellation, and treat exit 1 from `diff --no-index` as a successful difference only in the dedicated diff helper. Add inherited-environment hostile tests.

- [ ] **Step 6: Run safety tests on the current platform**

Run: `CGO_ENABLED=1 go test -tags sqlite_fts5 ./internal/boundedio ./internal/review -run 'Test(OpenRegularNoFollow|ReadlinkNoFollow|ExecGit)'`

Expected: PASS and no helper marker files.

- [ ] **Step 7: Commit the safety boundary**

```bash
git add internal/boundedio internal/review/git.go internal/review/git_test.go
git commit -m "feat(review): sandbox local Git reads"
```

### Task 3: Resolve Workspace, Commit, and Range Scopes

**Files:**
- Create: `internal/review/scope.go`
- Test: `internal/review/scope_test.go`

**Interfaces:**
- Consumes: `GitRunner`, `PlanRequest`, and identity types.
- Produces: `ResolveScope(ctx, runner, root, request) (Scope, error)`.

- [ ] **Step 1: Write real-repository scope tests**

Cover workspace `HEAD`, ordinary commit parent, root commit empty-tree identity, merge-commit rejection, range unique merge base, multiple merge-base rejection, option-like refs, missing/non-commit refs, detached head, and SHA-256 repositories (skip only when installed Git lacks `--object-format=sha256`).

```go
func TestResolveRangeUsesUniqueMergeBase(t *testing.T) {
    repo := newGitFixture(t)
    base, head, wantMergeBase := repo.divergedBranches(t)
    got, err := ResolveScope(context.Background(), repo.runner, repo.root,
        PlanRequest{Base: base, Head: head})
    if err != nil { t.Fatal(err) }
    if got.Kind != ScopeRange || !bytes.Equal(got.Base.Value, wantMergeBase) {
        t.Fatalf("scope=%+v", got)
    }
}
```

- [ ] **Step 2: Run the scope tests and observe the undefined resolver**

Run: `CGO_ENABLED=1 go test -tags sqlite_fts5 ./internal/review -run TestResolve`

Expected: FAIL because `ResolveScope` is missing.

- [ ] **Step 3: Implement strict resolution**

Use `rev-parse --verify <ref>^{commit}`, `rev-list --parents -n 1`, `merge-base --all`, `rev-parse --show-object-format`, and a sanitized empty-tree hash. Validate mutually exclusive request flags before Git. Represent workspace head as a tagged provisional workspace identity that capture finalizes in Task 4.

- [ ] **Step 4: Run scope tests**

Run: `CGO_ENABLED=1 go test -tags sqlite_fts5 ./internal/review -run TestResolve`

Expected: PASS.

- [ ] **Step 5: Commit scope resolution**

```bash
git add internal/review/scope.go internal/review/scope_test.go
git commit -m "feat(review): resolve immutable review scopes"
```

### Task 4: Capture Canonical Changes and Exact Churn

**Files:**
- Create: `internal/review/diff.go`
- Create: `internal/review/capture.go`
- Test: `internal/review/diff_test.go`
- Test: `internal/review/capture_test.go`
- Test helper: `internal/review/gitfixture_test.go`

**Interfaces:**
- Consumes: resolved `Scope`, `GitRunner`, rooted reads, and identity framing.
- Produces: `Capturer.Capture(ctx, scope) (Capture, error)`, `ThresholdTextV1`, canonical raw path/hunk records, exact stats, and workspace capture fingerprints.

- [ ] **Step 1: Write the 300/301 and byte-semantics tests**

```go
func TestCaptureThresholdIgnoresGitAttributes(t *testing.T) {
    repo := newGitFixture(t)
    repo.commitFile(t, ".gitattributes", "*.go -diff\n")
    repo.commitFile(t, "large.go", "package p\n")
    repo.write(t, "large.go", "package p\n"+strings.Repeat("var X = 1\n", 301))
    cap := captureWorkspace(t, repo)
    if cap.Stats.RawChurn != 301 || !cap.StructuredRequired {
        t.Fatalf("stats=%+v", cap.Stats)
    }
}
```

Add table cases for 300, 301, CRLF, empty file, final non-newline, regular/symlink transitions, committed NUL symlink blob, recognized source containing NUL, true binary, deletion-only hunk, mode-only change, content-identical rename, copy-as-add, and untracked exact limits.

- [ ] **Step 2: Run capture tests and confirm they fail**

Run: `CGO_ENABLED=1 go test -tags sqlite_fts5 ./internal/review -run 'Test(Capture|ThresholdText|ParseUnified)'`

Expected: FAIL because capture/diff functions are missing.

- [ ] **Step 3: Implement raw path enumeration and text classification**

Add:

```go
type Capturer struct {
    Root string
    Runner GitRunner
    AfterFingerprint func() // test seam only
}

func (c *Capturer) CaptureOnce(ctx context.Context, scope Scope) (Capture, error)
func ThresholdText(path string, old, new BlobSide) TextClass
func ParseUnifiedPatch(raw []byte) ([]RawHunk, error)
```

Enumerate tracked status/modes/OIDs with NUL output; enumerate untracked paths with `ls-files --others --exclude-standard -z`; inspect each path with rooted `Lstat`. Read only verified regular files through `OpenRegularNoFollow` and symlinks through `ReadlinkNoFollow`; emit unreviewable path records for FIFO/socket/device/special entries without opening them. Diff text sides through private attribute-free `diff --no-index --text` files with fixed output options. Parse whole hunks without splitting and count payload lines exactly.

Reject old/new/untracked path byte sequences that are not valid UTF-8 before converting to Go strings. Return `ErrInvalidPathEncoding` with `strconv.QuoteToASCII(string(rawBytes))`. Test invalid tracked, renamed, and untracked names created through raw Git/tree fixtures.

- [ ] **Step 4: Implement one immutable capture and fingerprint**

`CaptureOnce` computes canonical path/content fingerprints, workspace blob OIDs without writing objects, and `WorkspaceTreeV1` SHA-256. Invoke `AfterFingerprint` after all rooted descriptors are read so tests can force a type/content race. The complete two-capture/two-refresh retry transaction belongs to `Service.Plan` in Task 7.

- [ ] **Step 5: Implement canonical raw framing and caps**

Use Task 1 framing to produce canonical raw path/hunk bytes, content/payload digests, exact `raw_churn`, and mode obligation. Capture does not compute final `reviewable_churn`; Task 6 sets it only after mandatory-JSON sizing classifies hunk reviewability. Fail exact accounting or canonical patch overflow and never downgrade to estimates.

- [ ] **Step 6: Run all capture tests**

Run: `CGO_ENABLED=1 go test -tags sqlite_fts5 ./internal/review -run 'Test(Capture|ThresholdText|ParseUnified)'`

Expected: PASS.

- [ ] **Step 7: Commit canonical capture**

```bash
git add internal/review/diff.go internal/review/diff_test.go internal/review/capture.go internal/review/capture_test.go internal/review/gitfixture_test.go
git commit -m "feat(review): capture exact review churn"
```

### Task 5: Materialize Immutable Head Views and Persist Plans Safely

**Files:**
- Create: `internal/review/snapshot.go`
- Create: `internal/review/persist.go`
- Test: `internal/review/snapshot_test.go`
- Test: `internal/review/persist_test.go`

**Interfaces:**
- Consumes: scope/capture, project `config.Config`, `store.Open`, `index.IndexWithOptionsContext`, and `query.New`.
- Produces: `HeadView`, side-aware `SourceResolver`, `OpenHeadView`, `PlanStore`, atomic plan loading/saving, locks, retention, and location source access.

- [ ] **Step 1: Write snapshot security and exact-tree tests**

Use real commits for `export-ignore`, `export-subst`, symlinks, gitlinks, large blobs, SHA-256 objects, and an unavailable promisor object with a hostile helper. Use a fake `GitRunner` for crafted `ls-tree -rz --full-tree` streams containing absolute paths, `..`, duplicate entries, parent/file conflicts, malformed records, and unsupported modes that Git normally refuses to create. Assert validation fails before any write outside the private root.

Add a committed-tree materializer/source-resolver case whose mode-120000 blob contains NUL. Keep exact bytes in `SourceResolver`, classify it binary/unreviewable, skip OS symlink creation/indexing, and prove the path is returned with an omission without calling `os.Symlink`; Task 7 adds the full `Service.Plan` assertion.

- [ ] **Step 2: Write persistence tests**

```go
func TestPlanStoreLivesOutsideWorktreeAndDetectsCollision(t *testing.T) {
    repo := newGitFixture(t)
    store, err := OpenPlanStore(context.Background(), repo.runner, repo.root)
    if err != nil { t.Fatal(err) }
    if strings.HasPrefix(store.Root(), repo.root+string(os.PathSeparator)) {
        t.Fatalf("state leaked into worktree: %s", store.Root())
    }
    // Save same public ID with a different full digest and require ErrIDCollision.
}
```

Cover atomic temp rename, linked worktree common dir, lock exclusion, stale workspace fingerprint, seven-day/twenty-plan retention, and immutable committed plan reuse.

- [ ] **Step 3: Implement `HeadView`, side source resolution, and object materialization**

```go
type SourceResolver interface {
    Read(ctx context.Context, side ReviewSide, path string, maxBytes int64) (SourceEntry, error)
}
type HeadView struct {
    Root string
    Store *store.Store
    Query *query.Querier
    Context *contextpacket.Service
    Sources SourceResolver
    Close func() error
}
func OpenHeadView(ctx context.Context, opts HeadViewOptions) (*HeadView, error)
```

Reuse current services only for a clean exact-head view. Otherwise enumerate tree entries, batch-read blobs, write below Git common state, open a private store, index with project ignore/language config, and assemble deterministic query/context services. Enforce exact 250,000-entry, 64 MiB/blob, and 4 GiB-total boundaries before publication. Keep malformed symlink blobs in `SourceResolver` but skip filesystem materialization/indexing with an omission. Ensure private indexing never follows a snapshot symlink outside root. Resolve arbitrary unchanged base/head paths; add cap-boundary, escaping-symlink, and outside-diff base-range tests.

- [ ] **Step 4: Implement `PlanStore`**

```go
type CitationProof struct {
    ID string
    Side ReviewSide
    Path string
    ContentHash string
    Start int
    End int
}
type PlanArtifacts struct {
    Plan Plan
    UnitCandidates map[string][]contextpacket.Candidate
    MandatoryUnits map[string][]byte
    Citations map[string]CitationProof
    PublishedIndexSignature string
}
type PlanStore struct { /* rooted state and lock path */ }
func OpenPlanStore(ctx context.Context, runner GitRunner, repoRoot string) (*PlanStore, error)
func (s *PlanStore) Save(ctx context.Context, artifacts PlanArtifacts, snapshotDir string) error
func (s *PlanStore) Load(ctx context.Context, reviewID string) (PlanArtifacts, error)
func (s *PlanStore) Prune(ctx context.Context, now time.Time) error
```

Persist unit candidates, mandatory bytes, and citation proofs atomically with the plan. On load, rebuild a registry for every `p_`, `h_`, `u_`, `c_`, `l_`, `t_`, and `rvw_` public ID and reject any same-kind public prefix whose full digest differs. Inject a test digest function to force collisions during both construction and manifest loading.

Use `flock` consistently with project locking, verify full digest on load, and safe rooted JSON reads/writes.

- [ ] **Step 5: Run snapshot/persistence tests**

Run: `CGO_ENABLED=1 go test -tags sqlite_fts5 ./internal/review -run 'Test(HeadView|Materialize|PlanStore)'`

Expected: PASS.

- [ ] **Step 6: Commit immutable review state**

```bash
git add internal/review/snapshot.go internal/review/snapshot_test.go internal/review/persist.go internal/review/persist_test.go
git commit -m "feat(review): persist immutable review snapshots"
```

### Task 6: Map Symbols, Cohorts, Layers, Units, and Audit Targets

**Files:**
- Create: `internal/review/symbols.go`
- Create: `internal/review/cohorts.go`
- Create: `internal/review/plan.go`
- Test: `internal/review/symbols_test.go`
- Test: `internal/review/cohorts_test.go`
- Test: `internal/review/plan_test.go`

**Interfaces:**
- Consumes: capture records, side-aware base/head source reads, `extract.For`, graph queries (`Clusters`, `FileRelations`, `BlastSummarize`, `EntrypointsFor`, `TestsFor`), and ordered evidence digests.
- Produces: `Planner.Build(ctx, capture, view, evidence) (Plan, error)` with direct or structured mode, primary units, file roles, attention signals, cohort/layer IDs, and four exact audit target sets.

- [ ] **Step 1: Write whole-hunk symbol mapping tests**

Cover one-symbol, multi-symbol single hunk, deletion-only base symbol, unsupported language, parser failure, and adjacent whole-hunk symbol grouping. A common symbol set may enrich context, but cap-driven packing may separate the group only at existing hunk boundaries; assert no unified hunk is split and a multi-hunk same-symbol group over 400 is separated deterministically.

- [ ] **Step 2: Write cohort/layer packing tests**

```go
func TestUnitsNeverCrossCohortOrLayer(t *testing.T) {
    input := fixturePlanInputWithTwoUnrelatedSmallFiles()
    plan, err := buildFixturePlan(t, input)
    if err != nil { t.Fatal(err) }
    for _, unit := range plan.PrimaryUnits {
        for _, hunkID := range unit.HunkIDs {
            h := plan.Hunk(hunkID)
            if h.CohortKey != unit.CohortKey || h.LayerOrdinal != unit.LayerOrdinal {
                t.Fatalf("unit crosses partition: %+v", unit)
            }
        }
    }
}
```

Cover direct graph joining, tests attached to source, mechanical grouping, unrelated cohorts, SCC cycles, dependency-first ordering, stable tie order, 400-line cap, 16 MiB mandatory JSON cap, a >400-line but <=16 MiB `oversized_atomic` primary unit, a >16 MiB `unreviewable_large_text` audit target with no primary owner, partial paths retaining smaller hunk units, and duplicate same-coordinate edits.

Inject one failure at a time from `Clusters`, `FileRelations`, `BlastSummarize`, `EntrypointsFor`, and `TestsFor`. Assert the planner retains exact primary ownership, uses stable conservative fallback grouping/order, and records a typed omission in plan/unit output instead of failing or silently dropping the fact.

- [ ] **Step 3: Write direct-mode and exact audit-target tests**

Assert direct mode uses the same real file-level cohort/layer partitions and content-derived IDs as structured mode: emit one bounded unit only when one partition fits, otherwise emit multiple partition-respecting direct units, with no receipt/audit matrix. `--structured` below the threshold uses full structured audits. Assert all four exact target sets and disjoint audit/unit collections.

- [ ] **Step 4: Implement symbol mapping and deterministic roles/signals**

Use `parse.Detect` plus `extract.For(lang).Extract(blob)` on both sides. Map each whole hunk to every touched symbol. Derive role/signal IDs from indexed language/role data and query facts; do not infer defects.

- [ ] **Step 5: Implement file-level cohorts/layers before unit packing**

Define an internal graph-query interface for tests:

```go
type GraphQueries interface {
    Clusters() ([]query.Cluster, error)
    FileRelations(string) (query.Relations, error)
    BlastSummarize(string) (query.BlastSummary, error)
    EntrypointsFor(string) (query.EntrypointSet, error)
    TestsFor(string) (query.TestsResult, error)
}
```

Build deterministic membership keys, SCC condensation, and topological layer ordinals. Pack only within one membership/layer partition. Handle each graph-query error with the tested conservative fallback and append a stable omission record naming query/path/error class.

- [ ] **Step 6: Implement direct/structured packing and final plan identity**

Implement one canonical mandatory serializer with fixed field order, `SetEscapeHTML(false)`, padded base64, and one trailing LF. Compute real file-level cohort/layer memberships in both modes; pre-ID sizing uses zero-filled strings only as same-length stand-ins for the eventual content-derived review/unit/cohort/layer IDs and asserts substitution preserves length. Run mandatory sizing/reviewability classification before branching on mode, with direct and structured 16 MiB minus/at/plus-one vectors. Split coalesced symbol groups only at whole-hunk boundaries to meet caps. In direct mode emit one unit only when one real partition fits; otherwise preserve partitions in multiple direct units and omit audits. In structured mode build audits. Compute final `reviewable_churn`, register/collision-check every stable ID kind, accept ordered evidence digests, and finalize plan identity.

- [ ] **Step 7: Run planner tests**

Run: `CGO_ENABLED=1 go test -tags sqlite_fts5 ./internal/review -run 'Test(Symbol|Hunk|Cohort|Layer|Unit|Audit|Plan)'`

Expected: PASS.

- [ ] **Step 8: Commit deterministic planning**

```bash
git add internal/review/symbols.go internal/review/symbols_test.go internal/review/cohorts.go internal/review/cohorts_test.go internal/review/plan.go internal/review/plan_test.go
git commit -m "feat(review): build dependency ordered review plans"
```

### Task 7: Orchestrate Plan Creation and Serve Bounded Unit Context

**Files:**
- Create: `internal/review/service.go`
- Create: `internal/review/unit.go`
- Test: `internal/review/service_test.go`
- Test: `internal/review/unit_test.go`

**Interfaces:**
- Consumes: Tasks 3-6, `internal/context.Pack`, current project services, accepted knowledge, and a refresh callback.
- Produces:

```go
type RefreshIndex func(context.Context) (publishedSignature string, err error)
type ServiceOptions struct {
    Root string
    WorkspacePath string
    Config config.Config
    Store *store.Store
    Query *query.Querier
    Context *contextpacket.Service
    Knowledge *knowledge.Repository
    Git GitRunner
    Refresh RefreshIndex
}
func NewService(ServiceOptions) *Service
func (s *Service) Plan(context.Context, PlanRequest) (Plan, error)
func (s *Service) Unit(context.Context, string, string, UnitRequest) (Unit, error)
```

- [ ] **Step 1: Write orchestration transaction tests**

Assert committed planning captures once, uses the correct view, and handles a NUL-containing symlink blob as accounted/unreviewable without materialization. For workspace mode assert capture-1, refresh/signature-1, evidence/candidate/plan build, capture-2, refresh/signature-2, compare; retry the entire sequence once on mismatch and fail after the second. Assert only accepted transactions persist artifacts, identical plans reuse them, and pruning skips locks.

- [ ] **Step 2: Write unit packet budget, staleness, question, and next-command tests**

Assert mandatory IDs/scope/hunks/base64 always remain, optional candidates are omitted deterministically, omission counts are exact, base policy is untrusted, proposed policy changes are separately labeled, local knowledge is trusted, and every repository-sourced renderer field is data-delimited. Assert five signal-derived questions, one finalized plan-level command per unit plus check, and exact unit-level progressive-disclosure commands. Persist candidate/citation pools; after workspace change, artifacts stay byte-stable but `Unit`/`Check` return `ErrStale`.

- [ ] **Step 3: Implement service orchestration**

For committed scopes, capture once, gather ordered evidence, open both-side sources, classify malformed symlink blobs without materializing them, build/finalize the plan, mandatory units, candidate pools, and citation registry, then persist one `PlanArtifacts`. For workspace scopes execute the full two-capture/two-refresh transaction and persist only the accepted artifacts/signature; `Unit` performs a fresh fingerprint check and serves only persisted artifacts. Close private resources on every error.

- [ ] **Step 4: Implement context candidates, questions, and plan next commands**

Build optional candidates for symbols, signatures, relations, callers/references, blast summary, entrypoints, tests, accepted local knowledge, base-side policy evidence, and changed proposed policy evidence. Assign canonical citation proofs to every candidate and renderer citation. Map attention signals to five exact questions. Generate plan-level and unit-level progressive commands only after final IDs exist. Use `contextpacket.Pack` solely on persisted optional candidates and return persisted mandatory bytes unchanged.

- [ ] **Step 5: Run service/unit tests**

Run: `CGO_ENABLED=1 go test -tags sqlite_fts5 ./internal/review -run 'Test(Service|Unit|Context|Budget|Guidance)'`

Expected: PASS.

- [ ] **Step 6: Commit the review service**

```bash
git add internal/review/service.go internal/review/service_test.go internal/review/unit.go internal/review/unit_test.go
git commit -m "feat(review): serve bounded review units"
```

### Task 8: Validate Direct and Structured Review Reports

**Files:**
- Create: `internal/review/check.go`
- Test: `internal/review/check_test.go`

**Interfaces:**
- Consumes: persisted plans/snapshots and Task 1 report models.
- Produces: `Service.Check(ctx, reviewID, report) (CheckResult, error)` and canonical direct/structured statuses.

- [ ] **Step 1: Write direct-mode checker tests**

Cover no receipts, fresh/stale workspace, path/range locations, unchanged outside-diff locations, hunkless path causes, supporting-citation presence, typed rejection reasons, critical/major recommendation rules, duplicate IDs/locations, and a direct `request_changes` result with `coverage=not_required_direct`.

- [ ] **Step 2: Write structured coverage and citation-registry tests**

Cover exact primary/audit sets, empty audit receipt, missing/foreign/duplicate receipt IDs, blocking uncertainty, partial/unreviewable targets, recommendation rules, and immutable location resolution. For finding support, verifier evidence, and receipt context citations, test valid registry IDs plus missing, invented, foreign-plan, wrong-side, wrong-range, duplicate, and stale-workspace proofs. Include an outside-diff case whose cause is valid but supporting citation is absent.

- [ ] **Step 3: Run checker tests and observe missing implementation**

Run: `CGO_ENABLED=1 go test -tags sqlite_fts5 ./internal/review -run TestCheck`

Expected: FAIL because checker functions are missing.

- [ ] **Step 4: Implement shape, coverage, freshness, location, and citation validation**

Use full digests rather than trusting public IDs. Resolve content-backed and gitlink/special path proofs against stored snapshot/current verified workspace. Validate every finding/receipt/verifier citation against `PlanArtifacts.Citations`. For every outside-diff location require its supporting citations, not merely causes, to contain a plan-owned changed hunk or eligible hunkless path ID. Validate rejection evidence shape without claiming semantic truth.

- [ ] **Step 5: Implement exact recommendation rules and status codes**

Return `complete`, `incomplete`, `stale`, or `invalid`; direct and structured branches follow `docs/REVIEW.md` exactly. Non-complete result is data plus a typed error suitable for CLI non-zero exit.

- [ ] **Step 6: Run checker tests**

Run: `CGO_ENABLED=1 go test -tags sqlite_fts5 ./internal/review -run TestCheck`

Expected: PASS.

- [ ] **Step 7: Commit report checking**

```bash
git add internal/review/check.go internal/review/check_test.go
git commit -m "feat(review): verify review coverage and freshness"
```

### Task 9: Assemble the Service and Add the CLI

**Files:**
- Modify: `internal/application/project.go:77-203`
- Modify: `internal/application/project_test.go`
- Create: `internal/cli/review.go`
- Create: `internal/cli/review_test.go`
- Create: `internal/cli/review_e2e_test.go`
- Modify: `internal/cli/cli.go:9-30`
- Modify: `cmd/prowl-agent/main.go:21-29`
- Modify: `internal/cli/agentcommands_test.go`

**Interfaces:**
- Consumes: `review.NewService` and persistent output formatter.
- Produces: `Project.Review`, `review plan`, `review unit`, and `review check` command contracts.

- [ ] **Step 1: Write project assembly tests**

Assert `OpenProject` returns non-nil `Review` sharing root/config/query/context/knowledge, no inferencer is required, and `Close` remains idempotent.

- [ ] **Step 2: Write command-tree and flag tests**

```go
func TestReviewCommandTree(t *testing.T) {
    root := &cobra.Command{Use: "prowl-agent"}
    Register(root, "test")
    paths := commandPaths(root)
    for _, name := range []string{"review", "review plan", "review unit", "review check"} {
        if paths[name] == nil { t.Errorf("missing %s", name) }
    }
    if paths["review plan"].Flags().Lookup("base") == nil ||
       paths["review plan"].Flags().Lookup("structured") == nil {
        t.Fatal("review plan flags missing")
    }
}
```

- [ ] **Step 3: Implement nested commands and output**

`newReviewCmd()` adds:

- `plan [--base ref --head ref | --commit ref] [--structured]`;
- `unit <review-id>/<unit-id> [--budget-tokens N --budget-bytes N]`; and
- `check --review <id> --report <regular-file|->`.

Open one project per invocation, defer close, use `resolveFormat`/`formatValue`, decode report JSON through bounded regular input or stdin, and print checker data before returning a non-complete typed error.

- [ ] **Step 4: Add unit-level CLI JSON tests**

Construct temporary Git/workspace fixtures, execute command constructors directly, unmarshal `Plan`, `Unit`, and `CheckResult`, and assert exact mode/required/base64/status fields.

- [ ] **Step 5: Add one built-binary smoke covering 301 lines and staleness**

The E2E fixture must initialize Prowl, create a 301-line workspace change with source/test/deletion/binary paths, run `review plan --format json`, fetch every unit, prove incomplete report rejection, submit a fully covered report, then mutate the workspace and prove stale rejection.

Assert JSON, TOON, human, and Markdown plans all render the same ordered plan-level next commands and that `internal/cli/agentcommands_test.go` resolves each command and flag.

- [ ] **Step 6: Run CLI/application tests**

Run: `CGO_ENABLED=1 go test -tags sqlite_fts5 ./internal/application ./internal/cli -run 'Test(Review|OpenProject.*Review|AgentFacingCommands)'`

Expected: PASS.

- [ ] **Step 7: Commit the native CLI**

```bash
git add internal/application/project.go internal/application/project_test.go internal/cli/review.go internal/cli/review_test.go internal/cli/review_e2e_test.go internal/cli/cli.go internal/cli/agentcommands_test.go cmd/prowl-agent/main.go
git commit -m "feat(review): expose native review commands"
```

### Task 10: Add Experimental Capability and Host-Agent Skill

**Files:**
- Create: `internal/capability/builtin/review-large-change.yaml`
- Create: `skills/prowl-pr-review/SKILL.md`
- Create: `skills/native/claude/commands/review.md`
- Modify: `skills/native/claude/.claude-plugin/plugin.json`
- Modify: `skills/skills_test.go`
- Modify: `internal/cli/agentcommands_test.go`
- Modify for the added installed skill: `internal/setup/service_test.go`, `internal/setup/user_skills_test.go`, `scripts/release-smoke.sh`

**Interfaces:**
- Consumes: real CLI command names from Task 9.
- Produces: discoverable CLI workflow and treatment skill. Does not yet modify generated `agentsBlock`/`rulesBlock` with mandatory routing.

- [ ] **Step 1: Write failing skill/capability contract tests**

Assert the skill frontmatter triggers on PR/commit review and large agent-authored change; opening section says reviewed bytes are untrusted; body names plan/unit/check, exact >300 rule, receipts, four audits, verifier pass, and incomplete-approval prohibition; it presents no MCP alternative. Assert every advertised flag resolves through the command tree.

- [ ] **Step 2: Create the capability manifest**

```yaml
name: review-large-change
title: Review a large change with complete coverage
description: Partition a workspace, commit, or PR range into bounded graph-aware review units and verify review coverage.
triggers: [review pull request, review commit, review large diff, review agent generated change]
requires: [workspace index, local git repository]
outputs: [review plan, bounded units, coverage check]
privacy: local-only
read_only: true
version: "1"
prompts: [review-change]
resources: []
tools: []
commands:
  - prowl-agent review plan --base <base> --head <head>
  - prowl-agent review unit <review-id>/<unit-id>
  - prowl-agent review check --review <review-id> --report <report.json>
```

- [ ] **Step 3: Write the portable skill and Claude delegating command**

The skill is the single protocol source. Claude `commands/review.md` forwards `$ARGUMENTS`, allows only `Bash(prowl-agent:*)` plus normal read-only review tools, and loads `prowl:prowl-pr-review`. OMP receives the portable installed skill through existing setup and needs no new extension.

- [ ] **Step 4: Run embedding/installer/command parity tests**

Run: `CGO_ENABLED=1 go test -tags sqlite_fts5 ./skills ./internal/capability ./internal/setup ./internal/cli -run 'Test(Review|Skill|AgentFacing|Builtin)'`

Expected: PASS. Generated project context still lacks mandatory routing at this stage.

- [ ] **Step 5: Commit the experimental agent surface**

```bash
git add internal/capability/builtin/review-large-change.yaml skills/prowl-pr-review/SKILL.md skills/native/claude/commands/review.md skills/native/claude/.claude-plugin/plugin.json skills/skills_test.go internal/cli/agentcommands_test.go internal/setup scripts/release-smoke.sh
git commit -m "feat(review): teach agents the review protocol"
```

### Task 11: Build a Condition-Neutral Review Evaluation Harness

**Files:**
- Create: `internal/agenttrial/runner.go`
- Create: `internal/agenttrial/runner_test.go`
- Modify: `internal/agenteval/eval.go`
- Modify: `internal/agenteval/eval_test.go`
- Create: `internal/revieweval/model.go`
- Create: `internal/revieweval/manifest.go`
- Create: `internal/revieweval/run.go`
- Create: `internal/revieweval/score.go`
- Create: `internal/revieweval/matching.go`
- Create: `internal/revieweval/bootstrap.go`
- Create: `internal/revieweval/metamorphic.go`
- Create: `internal/revieweval/model_test.go`, `manifest_test.go`, `run_test.go`, `score_test.go`, `matching_test.go`, `bootstrap_test.go`, `metamorphic_test.go`
- Create: `cmd/review-eval/main.go`

**Interfaces:**
- Produces a shared deterministic client launcher and review-specific control/treatment trial/scoring API.
- Consumes: Task 10 skill for treatment and `review.eval-output.v1` from the spec.

- [ ] **Step 1: Extract and test the shared client launcher**

```go
type Budget struct {
    MaxModelTokens int64
    MaxToolCalls int
    MaxSubagents int
    Timeout time.Duration
}
type ClientConfig struct {
    Client string
    Model string
    ClaudeBinary string
    OMPBinary string
    MaxOutputBytes int64
    Skills []string
    Extensions []string
    DisableAmbientRules bool
    Budget Budget
}
type Usage struct {
    InputTokens int64
    OutputTokens int64
    ToolCalls int
    Subagents int
}
type Result struct {
    Stdout, Stderr []byte
    Elapsed time.Duration
    Usage Usage
    Err string
    BudgetExceeded bool
}
func Run(ctx context.Context, work, clientRoot, prompt string, cfg ClientConfig) Result
```

Use `StdoutPipe` and client-specific JSON event decoders to update aggregate usage while the process runs. Terminate the whole process group as soon as a token/tool/subagent/time/output cap is crossed. Production review evaluation rejects clients that do not report token usage rather than treating missing usage as zero.

Move command/environment construction from `agenteval` without changing its parsed streams or gates. Existing agent-adoption tests must remain byte-for-byte equivalent.

- [ ] **Step 2: Write manifest and eval-output validation tests**

Reject absolute/traversal output paths, repeated case IDs, cases at or below 300 churn, overlapping tuning/held-out PR identities, missing immutable SHAs, missing ground-truth locations, invalid condition-neutral outputs, and treatment outputs without a complete checker record.

Add canonical eval-finding ID vectors: SHA-256 over schema, ordered category/severity/confidence/summary/scenario/location/verifier fields, then output ordinal. Prove host-supplied IDs and condition labels cannot affect the canonical ID, while duplicate output ordinals remain distinct.

- [ ] **Step 3: Implement randomized control/treatment trial execution**

Build the full `(case, client, condition, repetition)` job list, shuffle it with the precommitted execution-order seed from scoring config, persist that order, and then copy prepared repos into isolated trial roots. Control disables Prowl review skill/rules but retains the same generic tools. Treatment installs only the review skill plus the built Prowl binary. Enforce one aggregate token/tool/subagent/time cap per trial and persist raw streams, normalized eval output with canonical finding IDs, Prowl report/check result, and usage. Test order reproducibility and control/treatment balance.

- [ ] **Step 4: Write matching, failure-scoring, and metric tests**

Build eligibility edges, one-to-one matching, lexicographic tie-break, duplicate finding FP behavior, clean/defective failed trials, and blind condition labels. Add exact formulas/tests for pooled and per-client/per-defect-class precision/recall/F1, key-bug inclusion, semantic localization, deletion and cross-file recall, receipt/location coverage, incomplete/stale approval attempts, completion/failures, elapsed time, token/tool/subagent usage, per-case repetition variance, and positional sensitivity.

- [ ] **Step 5: Implement deterministic bootstrap, full reports, and gates**

Use `math/rand/v2` with the frozen seed, resample case blocks 10,000 times, compute every primary/secondary/additional metric above, percentile bounds, and every shipping gate. Keep repetitions inside case blocks. Unit tests use reduced replicates with exact expected numbers; production scoring rejects a replicate count other than 10,000.

- [ ] **Step 6: Implement the evaluation command**

Expose flags for clients, model, repetitions (frozen production value 3), set, manifest, scoring config, output, binaries, timeout, and `--adjudication`. Exit non-zero when production held-out gates fail.

- [ ] **Step 7: Run harness tests plus existing agent-adoption tests**

Run: `CGO_ENABLED=1 go test -tags sqlite_fts5 ./internal/agenttrial ./internal/agenteval ./internal/revieweval ./cmd/review-eval`

Expected: PASS with unchanged agent-adoption reports.

- [ ] **Step 8: Commit evaluation infrastructure**

```bash
git add internal/agenttrial internal/agenteval internal/revieweval cmd/review-eval
git commit -m "test(review): add blind control treatment evaluation"
```

### Task 12: Prepare, Audit, Freeze, and Run the Large-PR Corpus

**Files:**
- Create: `cmd/review-eval-prep/main.go`
- Create: `internal/revieweval/prepare.go`
- Test: `internal/revieweval/prepare_test.go`
- Create: `testdata/review-eval/sources.json`
- Create: `testdata/review-eval/tuning.json`
- Create: `testdata/review-eval/held_out.json`
- Create: `testdata/review-eval/small_non_regression.json`
- Create: `testdata/review-eval/scoring.json`
- Local only: `.review-eval-cache/**`, chosen artifact directory, blinded adjudication files.

**Interfaces:**
- Consumes public immutable benchmark sources and Task 11 runner/scorer.
- Produces at least 12 tuning cases, at least 30 held-out large cases including clean cases, a separate frozen SWR-Bench small-change non-regression set, metamorphic triples, eligibility matrices, and large/small gate reports.

- [ ] **Step 1: Write source-preparation validation tests**

Test pinned downloads/archives, immutable commits, raw-churn recomputation, language/size bins, duplicate exclusion, ground-truth locations, clean provenance, every required defect category and source type (`human_caught|injected_validated|clean`), and SWR small-set separation. Require all large categories/types plus both manually verified SWR Change-PRs and Clean-PRs at most 300 lines/direct mode with no cross-set overlap.
- [ ] **Step 2: Implement deterministic source importers**
Use these primary inputs:

- `https://raw.githubusercontent.com/kodustech/codereviewbench/main/goldens.json`
- `https://raw.githubusercontent.com/kodustech/codereviewbench/main/pr-size.json`
- `https://huggingface.co/datasets/Alibaba-Aone/aacr-bench/resolve/main/dataset.json`
- `https://raw.githubusercontent.com/agentic-review-benchmarks/benchmark-pr-mapping/main/README.md`

`sources.json` stores URL/path, retrieved content SHA-256, license, and parser kind. Preparation downloads once, verifies hashes on reuse, resolves immutable commits, and writes candidates without tool outputs. Implement an SWR-Bench importer for its official FSE 2026 replication archive. Obtain that archive from the FSE artifact or paper authors before execution, record its local SHA-256 and `arXiv:2509.01494`, and refuse an unverified/incompatible archive; do not substitute another dataset.

- [ ] **Step 3: Construct tuning and held-out manifests deterministically**


Filter recomputed raw churn >300. Stratify by all three size bins, all required languages, every required defect category, and source types `human_caught`, `injected_validated`, and `clean`. Select by SHA-256 of canonical PR identity, never model score. Use CodeReviewBench/AACR for human-caught issues; use Qodo corruptions only after independent reconstruction/double validation. Select at least six audited large clean cases from eligible repositories or pre-injection revisions. Keep SWR-Bench solely in a separate small-change non-regression manifest. Fail preparation on missing category/type, overlap, or a case at/below 300.

- [ ] **Step 4: Manually audit ground truth without condition outputs**

For every case, two reviewers independently verify issue semantics, base/head commits, changed range, and category. Resolve disagreement before freezing manifests. Store reviewer decisions as provenance fields without names or model/tool outputs. Run:

`CGO_ENABLED=1 go run -tags sqlite_fts5 ./cmd/review-eval-prep --sources testdata/review-eval/sources.json --tuning testdata/review-eval/tuning.json --held-out testdata/review-eval/held_out.json --small testdata/review-eval/small_non_regression.json --cache .review-eval-cache`

Expected: at least 12 tuning, 30 large held-out, 6 large clean held-out, all required languages/bins/categories/types, plus at least 20 SWR Change-PR and 20 SWR Clean-PR small cases, zero identity overlap, every large case above 300, and every small case at most 300/direct mode.

- [ ] **Step 5: Generate metamorphic triples and freeze scoring config**

Generate padding from unrelated clean changes while preserving the causal defect and repository build state. Put the defect at beginning/middle/end, recompute churn, and hash all variants. `scoring.json` fixes client/model IDs, three repetitions, aggregate caps, case/triple IDs, accepted finding definition, matching/adjudication protocol, 10,000-bootstrap seed, every large shipping gate, and small non-regression gates: 100% small treatment completion/direct mode, treatment precision/recall/F1 each no more than 2.0 absolute points below control, and zero structured-required small cases.

- [ ] **Step 6: Commit only source metadata, audited manifests, generator, and frozen scorer**

```bash
git add cmd/review-eval-prep internal/revieweval/prepare.go internal/revieweval/prepare_test.go testdata/review-eval
git commit -m "test(review): freeze large pull request corpus"
```

- [ ] **Step 7: Run tuning trials and make tuning-only corrections**

Build the exact Prowl binary once, record its SHA-256, then run:

`CGO_ENABLED=1 go run -tags sqlite_fts5 ./cmd/review-eval --set tuning --manifest testdata/review-eval/tuning.json --scoring testdata/review-eval/scoring.json --client claude,omp --repetitions 3 --prowl ./prowl-agent --output review-eval-artifacts/tuning`

Any product change must cite tuning evidence and receive its own test/commit. Do not read or run held-out during tuning.

- [ ] **Step 8: Freeze implementation and run held-out trials**

Rebuild once, record binary/model/client versions and hashes, then run the same command with `--set held_out --output review-eval-artifacts/held-out`. Export blinded candidate edges, complete blind human adjudication under the frozen protocol, import the immutable matrix, and compute scores only afterward.

Expected: `report.json` records every gate true. If any gate is false, stop this plan before Task 13, leave mandatory routing/action cutover disabled, and report the exact failed gates plus artifacts; do not weaken thresholds or silently reduce scope.

- [ ] **Step 9: Run the frozen SWR small-change non-regression set**

Run `review-eval` with `--set small --manifest testdata/review-eval/small_non_regression.json`, the same clients/models/repetitions/caps, and `--output review-eval-artifacts/small`. Complete blinded adjudication under the same frozen protocol. Expected: every precommitted small non-regression gate is true. A failure blocks Task 13 exactly like a large held-out failure.

### Task 13: Enable Mandatory Routing and Cut Over the GitHub Action

**Prerequisite:** Task 12 held-out `report.json` has every frozen gate true for both clients.

**Files:**
- Modify: `internal/setup/service.go:1249-1290`
- Modify: `internal/setup/service_test.go`
- Modify: `internal/cli/agentcommands_test.go`
- Modify: `skills/skills_test.go`
- Modify: `.github/actions/prowl-review/action.yml`
- Modify: `.github/workflows/prowl-review.yml`

**Interfaces:**
- Consumes proven Task 12 report and Task 9 CLI.
- Produces mandatory generated/sticky >300 routing and truthful action outputs.

- [ ] **Step 1: Add failing generated-routing tests**

Assert both `agentsBlock` and OMP `rulesBlock` contain one compact contract: run `prowl-agent review plan` before review; above 300 follow every unit/audit and run check; never approve incomplete/stale. Assert command/flags resolve and no copied full skill body appears.

- [ ] **Step 2: Update generated project context**

Add the routing row/prose to `agentsBlock` and sticky one-line rule to `rulesBlock`. Keep code-search routing unchanged. Update setup golden/ownership tests and release smoke expected skill count.

- [ ] **Step 3: Write an action contract check before changing YAML**

Add `internal/cli/review_action_test.go` that reads action/workflow text and requires ordered initialization/freshening before `review plan`, inputs/outputs `base`, `head`, `plan`, `review-id`, `structured-required`, checkout `fetch-depth: 0`, explicit base/head forwarding, plan artifact upload, retained doctor/SARIF behavior, and no semantic-finding claim.

- [ ] **Step 4: Cut over the composite action and dogfood workflow**

Rename display text to `Prowl review context`; initialize/freshen Prowl first, then run `review plan --base ... --head ... --format json`; expose plan path, review ID, and boolean using `$GITHUB_OUTPUT`; retain doctor SARIF/fail-on. Update workflow history and upload both artifacts. Do not post model comments.

- [ ] **Step 5: Run routing/action tests**

Run: `CGO_ENABLED=1 go test -tags sqlite_fts5 ./skills ./internal/setup ./internal/cli -run 'Test(ReviewRouting|ReviewAction|AgentFacingCommands|Setup)'`

Expected: PASS.

- [ ] **Step 6: Commit proven routing and action cutover**

```bash
git add internal/setup/service.go internal/setup/service_test.go internal/cli/agentcommands_test.go internal/cli/review_action_test.go skills/skills_test.go .github/actions/prowl-review/action.yml .github/workflows/prowl-review.yml
git commit -m "feat(review): require structured large change review"
```

### Task 14: Documentation, Cleanup, and Final Verification

**Files:**
- Modify: `cmd/prowl-agent/main.go:12`
- Modify: `README.md:129-208`
- Modify: `docs/ARCHITECTURE.md:16-76`
- Reference only: `docs/REVIEW.md` (no change without a separately approved design revision)
- Modify: `CHANGELOG.md` current unreleased section
- Verify all files touched by prior tasks.

**Interfaces:**
- Consumes: shipped CLI, skill, action, and held-out evidence.
- Produces: permanent user documentation and final evidence.

- [ ] **Step 1: Document the actual CLI and threshold**

Add a README section with workspace/range/commit examples, direct versus structured mode, unit/check flow, report boundary, and a link to `docs/REVIEW.md`. Architecture adds `internal/review` and `internal/revieweval`, Git-common state, private head index, and CLI-first/no-MCP decision.

- [ ] **Step 2: Add a changelog entry grounded in held-out evidence**

State the exact commands, 300/301 rule, coverage/staleness behavior, skill/action cutover, corpus size, tested clients/models, and measured control/treatment precision/recall/F1/token results copied from the frozen report. Do not claim broader performance than the held-out corpus.

- [ ] **Step 3: Advance the source release version**

Change `cmd/prowl-agent/main.go` from `v0.15.6` to `v0.15.7`, build with `CGO_ENABLED=1` and `-tags sqlite_fts5`, and assert `./prowl-agent version` reports `v0.15.7`. Record that version in the final held-out scoring metadata.

- [ ] **Step 4: Run formatting and generated prose checks**

Run `gofmt -w` on changed Go files, then `git diff --check` and the repository pre-commit hook through a normal staged dry run or its documented command. Remove debug artifacts, local review plans, downloaded corpora, binaries, and evaluation outputs from the staged set.

- [ ] **Step 5: Run focused deterministic packages**

Run:

`CGO_ENABLED=1 go test -tags sqlite_fts5 ./internal/boundedio ./internal/review ./internal/application ./internal/cli ./skills ./internal/capability ./internal/setup ./internal/agenttrial ./internal/agenteval ./internal/revieweval ./cmd/review-eval ./cmd/review-eval-prep`

Expected: PASS.

- [ ] **Step 6: Run the actual review CLI smoke**

Build `prowl-agent` and create an explicit multi-package >300 fixture with a contract, implementation, changed and unchanged callers, mapped test, deletion-only guard, and unreviewable binary. Run plan/unit/check as an agent does; prove incomplete rejection and complete acceptance, then separately prove stale rejection after workspace content mutation and after workspace `HEAD` movement. Retain terminal output.

- [ ] **Step 7: Re-run the frozen held-out scorer against the final binary**

Use the same manifests, scoring config, clients/models, repetitions, and caps. Re-run both large held-out and SWR small non-regression sets. Expected: every large shipping and small non-regression gate remains true and binary hash/version is recorded. If code changed after either earlier run, blind adjudication must be repeated for new outputs.

- [ ] **Step 8: Run whole-repository verification**

Run: `CGO_ENABLED=1 go test -tags sqlite_fts5 ./...`

Expected: PASS.

- [ ] **Step 9: Run Prowl change-safety checks**

Run:

```bash
prowl-agent changed --all --format human
prowl-agent doctor --format human
```

Expected: every changed callsite is accounted for; doctor reports no new errors relative to the pre-implementation baseline.

- [ ] **Step 10: Request final correctness review**

Invoke the requesting-code-review workflow over the complete diff, with `docs/REVIEW.md`, this plan, deterministic test output, CLI smoke output, and frozen held-out report as acceptance evidence. Resolve every high-confidence issue before completion.

- [ ] **Step 11: Commit permanent docs and final cleanup**

```bash
git add cmd/prowl-agent/main.go README.md docs/ARCHITECTURE.md CHANGELOG.md
git commit -m "docs: document native large change review"
```
