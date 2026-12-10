# Agent Exploration and Secret Redaction Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Stop prowl leaking secrets, and make the code's own prose, spans, and history first-class so an exploring agent stops falling back to `grep` and `read`.

**Architecture:** Four independently shippable phases, all zero-model. Phase 1 masks secret-shaped values in the extractor so the index never stores them. Phase 2 extracts doc comments at index time into a new `symbols.doc` column with its own FTS table, then fuses doc hits into search by reciprocal rank and surfaces the first sentence in `outline`. Phase 3 adds `span <symbol>` returning current line range plus a digest. Phase 4 adds `history <symbol>` over `git log -L`.

**Tech Stack:** Go 1.x, SQLite via `mattn/go-sqlite3` with the `sqlite_fts5` build tag, `sqlite-vec`, tree-sitter via `internal/parse`, cobra CLI. Build and test with `CGO_ENABLED=1 go test -tags sqlite_fts5 ./...`.

**Spec:** `docs/superpowers/specs/2026-08-16-agent-exploration-and-redaction-design.md`

## Global Constraints

Every task's requirements implicitly include these. Values copied verbatim from the spec.

- **C1** No new runtime dependency and no new model.
- **C2** Index throughput stays above 500 chunks/second (bundled embedder sustains ~650; hermes indexes 80,326 chunks in 44 s).
- **C3** Added per-query work stays under ~100 ms (a whole warm query is 0.85 s).
- **C4** Redaction is not a filter on output; the on-disk index must never hold the secret.
- **C5** Any new ranking signal fuses with the existing `source > tests > docs > vendored` tiering, never replaces it.
- **C6** `--format toon|json|human|markdown` and the MCP surface stay in step; the MCP tool-descriptor digest test pins that contract.
- Commit style is conventional commits (`fix(scope):`, `feat(scope):`, `perf(scope):`).
- A pre-commit hook rejects em-dashes, AI tool names, authorship trailers, and marketing filler. Use `--` or plain punctuation. **Never write GitHub's CI-skip token in a commit message, even in prose** -- it silently suppresses every workflow.
- Any change to `schema.sql` requires bumping `SchemaVersion` in `internal/store/store.go:24` (currently `3`), which forces existing indexes to rebuild.

## File Structure

| file | responsibility |
|---|---|
| `internal/redact/redact.go` (create) | Secret detection and masking. Pure functions, no I/O, no deps. |
| `internal/redact/redact_test.go` (create) | Detection precision and recall against real-looking credentials and normal code. |
| `internal/parse/extract/doc.go` (create) | Canonical leading-doc-comment extraction, shared by the extractor and `def`. |
| `internal/parse/extract/extract.go` (modify) | Add `Doc` to `Symbol`; strip comments from `Signature`. |
| `internal/store/schema.sql` (modify) | `symbols.doc` column, `fts_docs` virtual table and triggers. |
| `internal/store/graph.go` (modify) | Carry `Doc` through `store.Symbol` and its insert. |
| `internal/store/docs_reads.go` (create) | `ChunksByDocMatch` -- doc-field retrieval returning chunk hits. |
| `internal/query/search_fuse.go` (create) | Variadic reciprocal-rank fusion, replacing the two-list `fuseRRF`. |
| `internal/query/span.go` (create) | `Span` projection: current line range plus digest. |
| `internal/query/history.go` (create) | `History` projection over `git log -L`. |
| `internal/cli/query.go` (modify) | Register `span` and `history` subcommands. |

---

## Phase 1: Secret redaction

Ships first because it is a live leak: `search` returns a hardcoded credential verbatim and stores it in cleartext in `.prowl/index.db`.

### Task 1: Secret detection and masking

**Files:**
- Create: `internal/redact/redact.go`
- Test: `internal/redact/redact_test.go`

**Interfaces:**
- Consumes: nothing.
- Produces: `redact.Text(s string) (string, int)` returning masked text and the number of values masked. `redact.Mask` is the replacement marker constant.

- [ ] **Step 1: Write the failing test**

```go
package redact

import "strings"
import "testing"

func TestTextMasksProviderCredentials(t *testing.T) {
	cases := []struct{ name, in, leak string }{
		{"stripe", `STRIPE_TOKEN = "sk_live_51H8xQ2eZvKYlo2CabcdefghijklmnopQRST"`, "sk_live_51H8xQ2eZvKYlo2C"},
		{"openai", `key = "sk-proj-1234567890abcdefGHIJKLMNOPqrstuvwxyz0987654321"`, "sk-proj-1234567890abcdef"},
		{"github", `token: ghp_1234567890abcdefghijklmnopqrstuvwx`, "ghp_1234567890abcdef"},
		{"aws id", `AWS_ACCESS_KEY_ID=AKIAIOSFODNN7EXAMPLE`, "AKIAIOSFODNN7EXAMPLE"},
		{"url creds", `DATABASE_URL=postgres://admin:sup3rs3cr3tpw@db.internal:5432/prod`, "sup3rs3cr3tpw"},
		{"private key", "-----BEGIN RSA PRIVATE KEY-----\nMIIEowIBAAKCAQEA1234\n-----END RSA PRIVATE KEY-----", "MIIEowIBAAKCAQEA1234"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, n := Text(c.in)
			if n == 0 {
				t.Fatalf("nothing masked in %q", c.in)
			}
			if strings.Contains(got, c.leak) {
				t.Fatalf("secret survived masking: %q", got)
			}
			if !strings.Contains(got, Mask) {
				t.Fatalf("no mask marker in %q", got)
			}
		})
	}
}

// The identifier must survive so retrieval still answers "where is this set".
func TestTextKeepsSurroundingCode(t *testing.T) {
	got, n := Text(`STRIPE_TOKEN = "sk_live_51H8xQ2eZvKYlo2CabcdefghijklmnopQRST"`)
	if n != 1 {
		t.Fatalf("masked %d values, want 1", n)
	}
	if !strings.Contains(got, "STRIPE_TOKEN") {
		t.Fatalf("identifier lost: %q", got)
	}
}

// False positives are the real risk: masking ordinary code would hide the very
// lines an agent is looking for.
func TestTextLeavesOrdinaryCodeAlone(t *testing.T) {
	ordinary := []string{
		`func BuildVectors(ctx context.Context, s *store.Store) (VectorPass, error) {`,
		`const releaseAt = "https://github.com/neur0map/prowl-agent/releases/download/"`,
		`hash := sha256.Sum256(body)`,
		`// Applies pattern matching to mask API keys, tokens, and credentials.`,
		`import "github.com/prowl-agent/prowl-agent/internal/store"`,
		`sum := "d41d8cd98f00b204e9800998ecf8427e"`,
		`css := "#cdd6f4"`,
	}
	for _, in := range ordinary {
		if got, n := Text(in); n != 0 {
			t.Fatalf("false positive on %q -> %q", in, got)
		}
	}
}
```

- [ ] **Step 2: Run test to verify it fails**

Run: `CGO_ENABLED=1 go test -tags sqlite_fts5 ./internal/redact/`
Expected: FAIL -- `undefined: Text`, `undefined: Mask`.

- [ ] **Step 3: Write minimal implementation**

```go
// Package redact masks secret-shaped values before they are stored. prowl indexes
// whatever a repository contains, including credentials committed in source, and
// every retrieval path emits stored text into an agent's context. Masking at index
// time rather than on output is deliberate: an output filter still leaves the
// on-disk index a cleartext secret store.
//
// The identifier and structure around a value are preserved, so "where is the
// stripe token set" still resolves; only the value itself is destroyed.
package redact

import (
	"math"
	"regexp"
	"strings"
)

// Mask replaces a detected secret value.
const Mask = "[redacted]"

// provider matches credentials whose shape is unambiguous: a vendor prefix, an
// AWS key id, a JWT, or a PEM body. These need no entropy check.
var provider = regexp.MustCompile(
	`(?:sk|pk|rk)_(?:live|test)_[A-Za-z0-9]{16,}` +
		`|sk-(?:proj-)?[A-Za-z0-9_-]{20,}` +
		`|gh[pousr]_[A-Za-z0-9]{20,}` +
		`|xox[abposr]-[A-Za-z0-9-]{10,}` +
		`|AKIA[0-9A-Z]{16}` +
		`|AIza[0-9A-Za-z_-]{35}` +
		`|eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}`)

// pemBody matches the base64 payload inside a private key block.
var pemBody = regexp.MustCompile(`(?s)(-----BEGIN [A-Z ]*PRIVATE KEY-----)(.*?)(-----END [A-Z ]*PRIVATE KEY-----)`)

// urlCreds matches the password field of a URL userinfo section.
var urlCreds = regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.-]*://[^\s:/@]+:)([^\s@/]{4,})(@)`)

// assigned matches a quoted or bare value assigned to a secret-sounding name. The
// name alone is not enough, so the value must also look random (see randomEnough).
var assigned = regexp.MustCompile(
	`(?i)([A-Za-z0-9_.\-]*(?:secret|passwd|password|token|api[_-]?key|apikey|access[_-]?key|private[_-]?key|credential|auth)[A-Za-z0-9_.\-]*\s*[:=]\s*)` +
		`("[^"\n]{12,}"|'[^'\n]{12,}'|[A-Za-z0-9_\-./+=]{12,})`)

// Text masks every secret-shaped value in s, returning the result and how many
// values were masked.
func Text(s string) (string, int) {
	n := 0
	count := func(string) {} // placeholder replaced below

	out := pemBody.ReplaceAllStringFunc(s, func(m string) string {
		g := pemBody.FindStringSubmatch(m)
		n++
		return g[1] + "\n" + Mask + "\n" + g[3]
	})
	out = provider.ReplaceAllStringFunc(out, func(string) string {
		n++
		return Mask
	})
	out = urlCreds.ReplaceAllStringFunc(out, func(m string) string {
		g := urlCreds.FindStringSubmatch(m)
		n++
		return g[1] + Mask + g[3]
	})
	out = assigned.ReplaceAllStringFunc(out, func(m string) string {
		g := assigned.FindStringSubmatch(m)
		value := strings.Trim(g[2], `"'`)
		if !randomEnough(value) {
			return m
		}
		n++
		quote := ""
		if strings.HasPrefix(g[2], `"`) {
			quote = `"`
		} else if strings.HasPrefix(g[2], `'`) {
			quote = `'`
		}
		return g[1] + quote + Mask + quote
	})
	_ = count
	return out, n
}

// randomEnough reports whether a value carries enough Shannon entropy per
// character to be a credential rather than prose, a path, or an identifier. The
// threshold keeps `password = "changeme"` and `token = "TODO"` out, which is
// correct: those are not secrets, and masking them would hide real code.
func randomEnough(v string) bool {
	if len(v) < 12 {
		return false
	}
	if strings.ContainsAny(v, " \t") || strings.Contains(v, "://") {
		return false
	}
	freq := map[rune]float64{}
	for _, r := range v {
		freq[r]++
	}
	total := float64(len([]rune(v)))
	var h float64
	for _, c := range freq {
		p := c / total
		h -= p * math.Log2(p)
	}
	return h >= 3.2
}
```

- [ ] **Step 4: Run test to verify it passes**

Run: `CGO_ENABLED=1 go test -tags sqlite_fts5 ./internal/redact/ -v`
Expected: PASS for all three tests.

Remove the leftover `count`/`_ = count` lines flagged by `go vet`; they are scaffolding from the draft and must not survive.

- [ ] **Step 5: Commit**

```bash
git add internal/redact
git commit -m "feat(redact): mask secret-shaped values, keeping the identifier"
```

### Task 2: Mask at index time so the store never holds a secret

**Files:**
- Modify: `internal/index/index.go` (the `mapResult` function, around line 494, converts `extract.Result` into `store.*` rows)
- Test: `internal/index/redact_test.go` (create)

**Interfaces:**
- Consumes: `redact.Text(string) (string, int)` from Task 1.
- Produces: `index.Summary.Redacted int` -- count of masked values in the pass, for `doctor` and the init report.

- [ ] **Step 1: Write the failing test**

```go
package index

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/prowl-agent/prowl-agent/internal/store"
)

// A credential committed in source must not reach the index. Output filtering is
// not enough: chunks.text and the FTS index are on disk and are read by every
// retrieval path.
func TestIndexNeverStoresSecrets(t *testing.T) {
	root := t.TempDir()
	src := "# Load service credentials for billing.\n" +
		"STRIPE_TOKEN = \"sk_live_51H8xQ2eZvKYlo2CabcdefghijklmnopQRST\"\n\n" +
		"def load_credentials():\n    return STRIPE_TOKEN\n"
	if err := os.WriteFile(filepath.Join(root, "config.py"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := store.Open(filepath.Join(t.TempDir(), "i.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	summary, err := Index(s, root, nil)
	if err != nil {
		t.Fatal(err)
	}
	if summary.Redacted == 0 {
		t.Fatal("summary reported no redactions")
	}

	rows, err := s.SearchChunks("credentials", 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) == 0 {
		t.Fatal("precondition: the file must still be findable after masking")
	}
	for _, r := range rows {
		if strings.Contains(r.Snippet, "sk_live_51H8xQ2eZvKYlo2C") {
			t.Fatalf("secret leaked through search: %q", r.Snippet)
		}
	}
	var stored string
	if err := s.DB().QueryRow(`SELECT group_concat(text, '\n') FROM chunks`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stored, "sk_live_51H8xQ2eZvKYlo2C") {
		t.Fatal("secret stored in cleartext in chunks.text")
	}
	if !strings.Contains(stored, "STRIPE_TOKEN") {
		t.Fatal("identifier was destroyed along with the value")
	}
}
```

If `store.Store` has no exported `DB()` accessor, read the chunk text through the
existing `SearchChunks`/`ChunkAt` reads instead of adding one; do not widen the
store's public surface for a test.

- [ ] **Step 2: Run test to verify it fails**

Run: `CGO_ENABLED=1 go test -tags sqlite_fts5 ./internal/index/ -run TestIndexNeverStoresSecrets`
Expected: FAIL -- `summary.Redacted` undefined, and the secret is present in `chunks.text`.

- [ ] **Step 3: Write minimal implementation**

In `internal/index/index.go`, add `Redacted int` to `Summary`, and mask chunk text and symbol signatures inside `mapResult` before they become store rows:

```go
func mapResult(r extract.Result) ([]store.Symbol, []store.Resource, []store.RawEdge, []store.Chunk, int) {
	redacted := 0
	// ... existing symbol/resource/edge mapping, with:
	//   sig, n := redact.Text(c.Signature); redacted += n
	chunks := make([]store.Chunk, len(r.Chunks))
	for i, c := range r.Chunks {
		text, n := redact.Text(c.Text)
		redacted += n
		chunks[i] = store.Chunk{StartLine: c.StartLine, EndLine: c.EndLine, Text: text}
	}
	return syms, ress, edges, chunks, redacted
}
```

Thread the returned count into `Summary.Redacted` at the single call site of
`mapResult`, and add the import for `internal/redact`.

- [ ] **Step 4: Run tests to verify they pass**

Run: `CGO_ENABLED=1 go test -tags sqlite_fts5 ./internal/index/ ./internal/redact/`
Expected: PASS.

- [ ] **Step 5: Verify throughput did not regress (constraint C2)**

Run against the real corpus used to set the constraint:

```bash
cd /tmp/prowl-scale/hermes && rm -rf .prowl
time /path/to/prowl-agent init --no-input --integrations none
/path/to/prowl-agent status | grep Semantic
```

Expected: total under ~60 s and `Semantic: fully built`. Two regex passes over
80,326 chunks is the added cost; if this exceeds 60 s, precompile a combined
alternation and re-measure before continuing.

- [ ] **Step 6: Commit**

```bash
git add internal/index
git commit -m "fix(index): mask secrets before they are stored, not on output"
```

### Task 3: Report redactions through doctor

**Files:**
- Modify: `internal/doctor/doctor.go`
- Test: `internal/doctor/doctor_test.go`

**Interfaces:**
- Consumes: `index.Summary.Redacted` from Task 2.
- Produces: a `doctor` finding of kind `hardcoded_secret` with the file and count.

- [ ] **Step 1: Write the failing test**

```go
// Masking protects the index; reporting is what lets a human fix the repository.
func TestDoctorReportsHardcodedSecrets(t *testing.T) {
	// Arrange a store whose chunks contain the mask marker, which is the durable
	// record that a value was removed at index time.
	// (Follow the existing arrangement helper in this file for store setup.)
	findings := runDoctorForTest(t, withChunk("config.py", `STRIPE_TOKEN = "`+redact.Mask+`"`))
	var found bool
	for _, f := range findings {
		if f.Kind == "hardcoded_secret" && f.File == "config.py" {
			found = true
		}
	}
	if !found {
		t.Fatalf("no hardcoded_secret finding in %+v", findings)
	}
}
```

Reuse whatever store-arrangement helper `doctor_test.go` already provides rather
than inventing `withChunk`/`runDoctorForTest`; the names above stand in for the
existing ones.

- [ ] **Step 2: Run test to verify it fails**

Run: `CGO_ENABLED=1 go test -tags sqlite_fts5 ./internal/doctor/ -run TestDoctorReportsHardcodedSecrets`
Expected: FAIL -- no such finding kind.

- [ ] **Step 3: Write minimal implementation**

Add a check that counts chunks containing `redact.Mask` per file and emits one
finding per file:

```go
// hardcodedSecrets reports files where a credential was masked at index time. The
// mask marker is the durable evidence: the value itself was never stored.
func hardcodedSecrets(s *store.Store) ([]Finding, error) {
	rows, err := s.ChunksContainingMarker(redact.Mask)
	if err != nil {
		return nil, err
	}
	out := make([]Finding, 0, len(rows))
	for _, r := range rows {
		out = append(out, Finding{
			Kind:   "hardcoded_secret",
			File:   r.File,
			Detail: fmt.Sprintf("%d masked credential value(s); move them to the environment", r.Count),
		})
	}
	return out, nil
}
```

Add `ChunksContainingMarker(marker string) ([]MarkerCount, error)` to
`internal/store/docs_reads.go` (created in Phase 2; if Phase 2 has not landed,
create the file here) as
`SELECT f.rel_path, count(*) FROM chunks c JOIN files f ON f.id=c.file_id WHERE instr(c.text, ?) > 0 GROUP BY f.rel_path ORDER BY f.rel_path`.

- [ ] **Step 4: Run tests to verify they pass**

Run: `CGO_ENABLED=1 go test -tags sqlite_fts5 ./internal/doctor/ ./internal/store/`
Expected: PASS.

- [ ] **Step 5: Check the SARIF and shields formats still render**

Run: `CGO_ENABLED=1 go test -tags sqlite_fts5 ./internal/cli/ -run Doctor`
Expected: PASS. `doctor` supports `--format sarif|shields|json|human`; a new finding kind must not break them.

- [ ] **Step 6: Commit**

```bash
git add internal/doctor internal/store
git commit -m "feat(doctor): report files where credentials were masked at index time"
```

---

## Phase 2: Doc comments as a first-class field

The headline retrieval change. `redact.py` must climb from *absent from 50* into the top 5 for "keep secrets out of the log file".

### Task 4: Extract the leading doc comment once, in one place

**Files:**
- Create: `internal/parse/extract/doc.go`
- Modify: `internal/parse/extract/extract.go` (add `Doc` to `Symbol`, line 17-21)
- Modify: `internal/query/definition.go` (delete the local `docCommentStart`, lines 126-130, and call the shared helper)
- Test: `internal/parse/extract/doc_test.go` (create)

**Interfaces:**
- Consumes: nothing.
- Produces: `extract.DocCommentStart(lines []string, start int) int` (the existing behaviour, exported and shared) and `extract.DocSentence(doc string) string` returning the first sentence, trimmed of comment markers. `extract.Symbol` gains `Doc string`.

- [ ] **Step 1: Write the failing test**

```go
package extract

import "testing"

func TestDocSentenceStripsMarkersAndStopsAtFirstSentence(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"go line comments",
			"// ensureFresh brings the derived index up to date before any query is\n// served. A stale structural index is reindexed.",
			"ensureFresh brings the derived index up to date before any query is served."},
		{"python docstring",
			"\"\"\"Regex-based secret redaction for logs and tool output.\n\nApplies pattern matching to mask API keys.\n\"\"\"",
			"Regex-based secret redaction for logs and tool output."},
		{"block comment",
			"/* Warm loads model into memory. Best-effort. */",
			"Warm loads model into memory."},
		{"no terminator", "// helper for the thing", "helper for the thing"},
		{"empty", "", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := DocSentence(c.in); got != c.want {
				t.Fatalf("DocSentence()\n got %q\nwant %q", got, c.want)
			}
		})
	}
}

func TestDocCommentStartWalksContiguousComments(t *testing.T) {
	lines := []string{"package p", "", "// one", "// two", "func F() {}"}
	if got := DocCommentStart(lines, 5); got != 3 {
		t.Fatalf("DocCommentStart = %d, want 3", got)
	}
	// A blank line breaks the block: the comment above it is not this symbol's doc.
	lines = []string{"// stray", "", "func F() {}"}
	if got := DocCommentStart(lines, 3); got != 3 {
		t.Fatalf("DocCommentStart = %d, want 3 (blank line breaks the block)", got)
	}
}
```

- [ ] **Step 2: Run test to verify it fails**

Run: `CGO_ENABLED=1 go test -tags sqlite_fts5 ./internal/parse/extract/ -run TestDoc`
Expected: FAIL -- `undefined: DocSentence`, `undefined: DocCommentStart`.

- [ ] **Step 3: Write minimal implementation**

Create `internal/parse/extract/doc.go`. Move the body of
`internal/query/definition.go`'s `docCommentStart` verbatim into
`DocCommentStart` so behaviour is identical, then add:

```go
// DocSentence reduces a raw doc comment to its first sentence with comment
// markers removed. In a well-documented codebase this sentence is the symbol's
// contract, and it is what makes an outline decidable without opening the file.
func DocSentence(doc string) string {
	var b strings.Builder
	for _, line := range strings.Split(doc, "\n") {
		line = strings.TrimSpace(line)
		line = strings.TrimPrefix(line, "///")
		line = strings.TrimPrefix(line, "//")
		line = strings.TrimPrefix(line, "/*")
		line = strings.TrimPrefix(line, "*/")
		line = strings.TrimPrefix(line, "#")
		line = strings.TrimPrefix(line, `"""`)
		line = strings.TrimPrefix(line, "'''")
		line = strings.TrimSuffix(line, `"""`)
		line = strings.TrimSuffix(line, "'''")
		line = strings.TrimSuffix(line, "*/")
		line = strings.TrimSpace(strings.TrimPrefix(line, "*"))
		if line == "" {
			if b.Len() > 0 {
				break // a blank line ends the summary paragraph
			}
			continue
		}
		if b.Len() > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(line)
		if strings.HasSuffix(line, ".") {
			break
		}
	}
	s := strings.TrimSpace(b.String())
	if i := strings.Index(s, ". "); i >= 0 {
		s = s[:i+1]
	}
	return s
}
```

Add `Doc string` to `extract.Symbol`, populate it in each language extractor by
calling `DocCommentStart` against the file's lines and joining
`lines[docStart-1 : sym.StartLine-1]`, then replace the deleted
`docCommentStart` call in `definition.go` with `extract.DocCommentStart`.

- [ ] **Step 4: Run tests to verify they pass**

Run: `CGO_ENABLED=1 go test -tags sqlite_fts5 ./internal/parse/... ./internal/query/ -run 'Doc|Definition'`
Expected: PASS, including the existing `def` tests -- behaviour must be unchanged.

- [ ] **Step 5: Commit**

```bash
git add internal/parse/extract internal/query/definition.go
git commit -m "refactor(extract): share doc-comment extraction and add Symbol.Doc"
```

### Task 5: Store the doc and index it as its own FTS field

**Files:**
- Modify: `internal/store/schema.sql`
- Modify: `internal/store/store.go:24` (`SchemaVersion` 3 -> 4)
- Modify: `internal/store/graph.go` (`Symbol` struct line 9-14, and the symbol insert)
- Test: `internal/store/docs_test.go` (create)

**Interfaces:**
- Consumes: `extract.Symbol.Doc` from Task 4.
- Produces: `store.Symbol.Doc string`, a populated `symbols.doc` column, and an `fts_docs` table searchable by `MATCH`.

- [ ] **Step 1: Write the failing test**

```go
// The doc comment must be searchable on its own, because scoring it inside a
// 1,334-byte chunk buries it: the docstring that answers "keep secrets out of the
// log file" was absent from all 50 results before this field existed.
func TestDocFieldIsSearchableIndependentlyOfChunkText(t *testing.T) {
	s := openTmp(t)
	fid, err := s.UpsertFile(File{RelPath: "redact.py", Lang: "python", Hash: "h", Size: 1, MTime: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceFileGraph(fid, []Symbol{{
		Name: "redact_text", Kind: "function", StartLine: 10, EndLine: 20,
		Doc: "Regex-based secret redaction for logs and tool output.",
	}}, nil, nil, []Chunk{{StartLine: 10, EndLine: 20, Text: "def redact_text(s):\n    return _PATTERNS.sub(_mask, s)"}}); err != nil {
		t.Fatal(err)
	}
	hits, err := s.SearchDocs("secret logs", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) == 0 {
		t.Fatal("doc field did not match; the words appear only in the doc, not the code")
	}
	if hits[0].Name != "redact_text" || hits[0].File != "redact.py" {
		t.Fatalf("hit = %+v, want redact_text in redact.py", hits[0])
	}
}
```

- [ ] **Step 2: Run test to verify it fails**

Run: `CGO_ENABLED=1 go test -tags sqlite_fts5 ./internal/store/ -run TestDocField`
Expected: FAIL -- `Symbol` has no `Doc`, and `SearchDocs` is undefined.

- [ ] **Step 3: Write minimal implementation**

In `schema.sql`: add `doc TEXT` to the `symbols` table, add

```sql
CREATE VIRTUAL TABLE fts_docs USING fts5(doc, content='symbols', content_rowid='id');
```

and extend the existing `symbols_ai` / `symbols_ad` triggers to keep `fts_docs` in
step exactly as they do for `fts_symbols`. Bump `SchemaVersion` to `4`, which
forces existing indexes to rebuild and so backfills `doc` with no migration code.

Add `Doc string` to `store.Symbol`, include it in the insert, and add to a new
`internal/store/docs_reads.go`:

```go
// SearchDocs matches a query against symbol doc comments only. Doc prose is
// high-signal and short; scoring it inside its enclosing chunk lets thirty lines
// of imports outweigh eight lines of English.
func (s *Store) SearchDocs(query string, limit int) ([]SymbolHit, error) {
	rows, err := s.sql().Query(`SELECT sy.id, sy.name, sy.kind, IFNULL(sy.signature,''), f.rel_path,
		sy.start_line, sy.end_line
		FROM fts_docs JOIN symbols sy ON sy.id = fts_docs.rowid JOIN files f ON f.id = sy.file_id
		WHERE fts_docs MATCH ? ORDER BY bm25(fts_docs), sy.id LIMIT ?`, ftsQuote(query), limit)
	// scan into []SymbolHit exactly as SymbolsByKindContext does
}
```

Reuse the existing `ftsQuote` helper so a query with punctuation cannot produce
an FTS syntax error.

- [ ] **Step 4: Run tests to verify they pass**

Run: `CGO_ENABLED=1 go test -tags sqlite_fts5 ./internal/store/`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/store
git commit -m "feat(store): store symbol doc comments and index them as their own field"
```

### Task 6: Fuse doc hits into search

**Files:**
- Create: `internal/query/search_fuse.go`
- Create: `internal/store/docs_reads.go` additions (`ChunksByDocMatch`)
- Modify: `internal/query/query.go` (`hybrid`, around line 998, and the existing two-list `fuseRRF`)
- Test: `internal/query/search_docs_test.go` (create)

**Interfaces:**
- Consumes: `store.SearchDocs` from Task 5.
- Produces: `store.ChunksByDocMatch(query string, limit int) ([]ChunkHit, error)` and `fuseRRF(limit int, lists ...[]store.ChunkHit) []store.ChunkHit`.

- [ ] **Step 1: Write the failing test**

```go
// The regression this whole phase exists for: prose that answers the query lives
// in a doc comment inside a chunk dominated by code, and must still rank.
func TestSearchSurfacesDocOnlyMatches(t *testing.T) {
	s, err := store.Open(filepath.Join(t.TempDir(), "i.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	// Ten decoys whose code mentions "log" but whose purpose is unrelated, plus one
	// file whose doc comment is the answer and whose code shares no query token.
	mkDocFixture(t, s)
	hits, err := New(s).SimilarCode(context.Background(), "keep secrets out of the log file")
	if err != nil {
		t.Fatal(err)
	}
	var rank = -1
	for i, h := range hits {
		if h.File == "redact.py" {
			rank = i + 1
			break
		}
	}
	if rank == -1 || rank > 5 {
		t.Fatalf("redact.py rank = %d, want within the top 5", rank)
	}
}
```

Write `mkDocFixture` in the same file: eleven files inserted with
`UpsertFile` + `ReplaceFileGraph`, ten of them containing the word `log` in chunk
text with unrelated docs, and `redact.py` with
`Doc: "Regex-based secret redaction for logs and tool output. Masks API keys, tokens and credentials before they reach log files."`
and chunk text `def _sub(p, s):\n    return p.sub(_m, s)`.

- [ ] **Step 2: Run test to verify it fails**

Run: `CGO_ENABLED=1 go test -tags sqlite_fts5 ./internal/query/ -run TestSearchSurfacesDocOnly`
Expected: FAIL -- `redact.py rank = -1`, because nothing consults the doc field.

- [ ] **Step 3: Write minimal implementation**

Add to `internal/store/docs_reads.go`:

```go
// ChunksByDocMatch maps doc-comment matches onto the chunk that contains each
// matching symbol, so doc hits fuse into the same ranked list as text hits.
func (s *Store) ChunksByDocMatch(query string, limit int) ([]ChunkHit, error) {
	rows, err := s.sql().Query(`SELECT f.rel_path, c.start_line, c.end_line, substr(c.text,1,160)
		FROM fts_docs
		JOIN symbols sy ON sy.id = fts_docs.rowid
		JOIN files f ON f.id = sy.file_id
		JOIN chunks c ON c.file_id = sy.file_id AND sy.start_line BETWEEN c.start_line AND c.end_line
		WHERE fts_docs MATCH ? ORDER BY bm25(fts_docs), c.start_line LIMIT ?`, ftsQuote(query), limit)
	// scan into []ChunkHit as VectorSearch does
}
```

Create `internal/query/search_fuse.go` with a variadic `fuseRRF(limit int, lists ...[]store.ChunkHit)`, keeping the existing `k0 = 60.0` and the existing stable tie-break, and delete the two-list version. Then in `hybrid`, add the doc list as a third input:

```go
docs, docErr := q.s.ChunksByDocMatch(text, k)
if docErr != nil {
	docs = nil // doc matching is additive; never fail a search over it
}
return fuseRRF(k, vhits, docs, fts), nil
```

Order matters: `fuseRRF` breaks score ties by insertion order, so listing
`vhits, docs, fts` keeps the existing vector-first behaviour and inserts doc hits
ahead of pure text hits at equal rank. The lexical list stays last, so the
`source > tests > docs > vendored` tiering inside `searchChunksRanked` is
preserved rather than replaced (constraint C5).

Also update `SimilarCode`'s no-inferencer branch to fuse `searchChunksRanked` with
`ChunksByDocMatch`, so doc retrieval works with AI disabled.

- [ ] **Step 4: Run tests to verify they pass**

Run: `CGO_ENABLED=1 go test -tags sqlite_fts5 ./internal/query/ ./internal/store/`
Expected: PASS.

- [ ] **Step 5: Verify against the corpus that motivated this**

```bash
cd /tmp/prowl-scale/hermes && rm -rf .prowl
/path/to/prowl-agent init --no-input --integrations none
/path/to/prowl-agent search "keep secrets out of the log file" --format json \
  | jq -r 'to_entries[] | select(.value.file|test("redact")) | "rank \(.key+1): \(.value.file)"'
time /path/to/prowl-agent search "keep secrets out of the log file" >/dev/null
```

Expected: `agent/redact.py` appears, ideally within the top 5 (it was absent from
all 50). Query time must stay under ~1 s (constraint C3).

- [ ] **Step 6: Commit**

```bash
git add internal/query internal/store
git commit -m "feat(search): fuse doc-comment matches, so prose that answers the query ranks"
```

### Task 7: Put the purpose in `outline`, and comments out of `signature`

**Files:**
- Modify: `internal/query/outline.go` (`OutlineSymbol`, lines 15-22)
- Modify: `internal/parse/extract/extract.go` (signature construction)
- Modify: `internal/mcp/surface_test.go` (re-pin the descriptor digest)
- Test: `internal/query/outline_test.go`

**Interfaces:**
- Consumes: `store.Symbol.Doc` from Task 5, `extract.DocSentence` from Task 4.
- Produces: `OutlineSymbol.Doc string` with JSON tag `doc,omitempty`.

- [ ] **Step 1: Write the failing test**

```go
// outline is the "should I care about this file" call. Returning shape without
// purpose forces a second call (def or read) for almost every symbol.
func TestOutlineCarriesPurpose(t *testing.T) {
	q := indexed(t) // existing helper over testdata/sample-config
	out, err := q.Outline("internal/application/project.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range out.Symbols {
		if s.Name == "ensureFresh" {
			if s.Doc == "" {
				t.Fatal("ensureFresh has a doc comment but outline reported none")
			}
			if strings.Contains(s.Doc, "//") {
				t.Fatalf("comment markers leaked into doc: %q", s.Doc)
			}
			return
		}
	}
}

// Struct field comments used to leak into the signature, truncated and with
// markers inline, which wastes tokens and reads as garbage.
func TestOutlineSignatureHasNoCommentText(t *testing.T) {
	q := indexed(t)
	out, err := q.Outline("internal/application/project.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range out.Symbols {
		if strings.Contains(s.Signature, "//") || strings.Contains(s.Signature, "/*") {
			t.Fatalf("%s signature contains comment text: %q", s.Name, s.Signature)
		}
	}
}
```

Point the test at a fixture file inside `testdata/` that has both a documented
function and a struct with commented fields, rather than at a repository source
path, so the test does not break when this file is edited.

- [ ] **Step 2: Run test to verify it fails**

Run: `CGO_ENABLED=1 go test -tags sqlite_fts5 ./internal/query/ -run TestOutline`
Expected: FAIL on both -- `Doc` undefined, and comment text present in signatures.

- [ ] **Step 3: Write minimal implementation**

Add `Doc string` with tag `json:"doc,omitempty"` to `OutlineSymbol`, populate it
with `extract.DocSentence(sym.Doc)` in the outline query, and select `doc` in the
outline SQL. In the extractor's signature construction, drop comment nodes before
flattening: when walking a type's children to build the signature, skip nodes
whose kind is `comment`, `line_comment`, or `block_comment`.

- [ ] **Step 4: Run tests to verify they pass**

Run: `CGO_ENABLED=1 go test -tags sqlite_fts5 ./internal/query/ ./internal/parse/...`
Expected: PASS.

- [ ] **Step 5: Re-pin the MCP descriptor digest**

`OutlineSymbol` gains a field, so the `outline` tool's output schema changes.

Run: `CGO_ENABLED=1 go test -tags sqlite_fts5 ./internal/mcp/ -run TestCoreSurface`
Expected: FAIL, printing the new digest. Copy that digest into
`internal/mcp/surface_test.go` and re-run. Expected: PASS.

- [ ] **Step 6: Commit**

```bash
git add internal/query internal/parse internal/mcp
git commit -m "feat(outline): report each symbol's purpose and keep comments out of signatures"
```

---

## Phase 3: `span <symbol>`

### Task 8: Current span plus a drift digest

**Files:**
- Create: `internal/query/span.go`
- Modify: `internal/cli/query.go` (register the subcommand next to `newOutlineCmd`, around line 170)
- Test: `internal/query/span_test.go` (create)

**Interfaces:**
- Consumes: existing `store` symbol lookup (`FindSymbol` resolves a name to file and line range).
- Produces: `Querier.Span(name string) ([]SymbolSpan, error)` where

```go
type SymbolSpan struct {
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	File      string `json:"file"`
	LineStart int    `json:"line_start"`
	LineEnd   int    `json:"line_end"`
	Digest    string `json:"digest"` // first 12 hex chars of sha256 over the span's current bytes
}
```

- [ ] **Step 1: Write the failing test**

```go
// An agent's line numbers go stale the moment it edits. span answers "where is
// this now", and the digest lets a caller detect drift without re-reading.
func TestSpanReportsCurrentRangeAndDigest(t *testing.T) {
	q := indexed(t)
	spans, err := q.Span("Clusters")
	if err != nil {
		t.Fatal(err)
	}
	if len(spans) == 0 {
		t.Fatal("no span for a symbol that exists")
	}
	s := spans[0]
	if s.LineStart <= 0 || s.LineEnd < s.LineStart {
		t.Fatalf("bad range %d-%d", s.LineStart, s.LineEnd)
	}
	if len(s.Digest) != 12 {
		t.Fatalf("digest = %q, want 12 hex chars", s.Digest)
	}
	again, err := q.Span("Clusters")
	if err != nil {
		t.Fatal(err)
	}
	if again[0].Digest != s.Digest {
		t.Fatal("digest is not stable for unchanged source")
	}
}

func TestSpanDigestChangesWhenTheSpanChanges(t *testing.T) {
	// Write a two-function file, take its span, rewrite the body, re-index, and
	// assert the digest moved while the name resolved the same.
}
```

Fill in the second test with the same fixture style as the first; it must actually
edit the file on disk, re-run the indexer, and compare digests.

- [ ] **Step 2: Run test to verify it fails**

Run: `CGO_ENABLED=1 go test -tags sqlite_fts5 ./internal/query/ -run TestSpan`
Expected: FAIL -- `undefined: (*Querier).Span`.

- [ ] **Step 3: Write minimal implementation**

```go
// Span reports where a symbol currently lives plus a digest of those exact bytes.
// An agent's line numbers go stale the moment it edits; this is the cheap
// re-grounding call that avoids re-reading a file to find out.
func (q *Querier) Span(name string) ([]SymbolSpan, error) {
	hits, err := q.FindSymbol(name)
	if err != nil {
		return nil, err
	}
	out := make([]SymbolSpan, 0, len(hits))
	for _, h := range hits {
		body, err := q.readSpan(h.File, h.Line, h.EndLine)
		if err != nil {
			continue // a file removed since indexing is not a span
		}
		sum := sha256.Sum256(body)
		out = append(out, SymbolSpan{
			Name: h.Name, Kind: h.Kind, File: h.File,
			LineStart: h.Line, LineEnd: h.EndLine,
			Digest: hex.EncodeToString(sum[:])[:12],
		})
	}
	return out, nil
}
```

Reuse `definition.go`'s existing file-reading and line-slicing helper for
`readSpan` rather than adding a second reader. Register the command with the
existing `newQueryCmd` helper:

```go
func newSpanCmd() *cobra.Command {
	return newQueryCmd("span <name>", "Where a symbol currently is: file, line range, and a digest to detect drift", false, cobra.ExactArgs(1),
		func(_ context.Context, q *query.Querier, a []string) (any, error) { return q.Span(a[0]) })
}
```

and add `newSpanCmd()` to the `root.AddCommand(...)` list in `internal/cli/cli.go:22`.

- [ ] **Step 4: Run tests to verify they pass**

Run: `CGO_ENABLED=1 go test -tags sqlite_fts5 ./internal/query/ ./internal/cli/`
Expected: PASS.

- [ ] **Step 5: Smoke test the real command**

```bash
cd /home/nero/Work/prowl-agent
go build -tags sqlite_fts5 -o bin/prowl-agent ./cmd/prowl-agent
./bin/prowl-agent span ensureFresh
```

Expected: one row with `internal/application/project.go`, a plausible range, and a 12-character digest.

- [ ] **Step 6: Commit**

```bash
git add internal/query internal/cli
git commit -m "feat(span): report a symbol's current range and a digest to detect drift"
```

---

## Phase 4: `history <symbol>`

### Task 9: Commits that touched a symbol

**Files:**
- Create: `internal/query/history.go`
- Modify: `internal/cli/query.go`, `internal/cli/cli.go` (register)
- Test: `internal/query/history_test.go` (create)

**Interfaces:**
- Consumes: `Querier.Span` from Task 8 (file plus line range).
- Produces: `Querier.History(name string, limit int) ([]SymbolCommit, error)` where

```go
type SymbolCommit struct {
	Commit  string `json:"commit"`
	Author  string `json:"author"`
	Date    string `json:"date"`
	Subject string `json:"subject"`
	File    string `json:"file"`
}
```

- [ ] **Step 1: Write the failing test**

```go
// "Why does this exist" was answered with raw git during a real session, and it
// was decisive. This is that lookup, keyed to a symbol's line range.
func TestHistoryReturnsCommitsTouchingTheSymbol(t *testing.T) {
	root := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t",
			"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "--quiet")
	write := func(body string) {
		if err := os.WriteFile(filepath.Join(root, "a.go"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("package p\n\nfunc Target() int {\n\treturn 1\n}\n")
	git("add", "-A")
	git("commit", "-m", "feat: add Target")
	write("package p\n\nfunc Target() int {\n\treturn 2\n}\n")
	git("add", "-A")
	git("commit", "-m", "fix: correct Target")

	q := indexedAt(t, root) // index the temp repo
	commits, err := q.History("Target", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(commits) < 2 {
		t.Fatalf("got %d commits, want at least 2", len(commits))
	}
	if commits[0].Subject != "fix: correct Target" {
		t.Fatalf("newest = %q, want the fix commit first", commits[0].Subject)
	}
	if commits[0].Author == "" || commits[0].Date == "" || commits[0].Commit == "" {
		t.Fatalf("incomplete commit metadata: %+v", commits[0])
	}
}

// A repository without git, or a path outside it, must degrade rather than error.
func TestHistoryWithoutGitReturnsEmpty(t *testing.T) {
	q := indexed(t)
	if _, err := q.History("no-such-symbol-anywhere", 10); err != nil {
		t.Fatalf("History on a missing symbol should be empty, not an error: %v", err)
	}
}
```

Write `indexedAt(t, root)` alongside the existing `indexed(t)` helper; it does the
same thing but against a caller-supplied root.

- [ ] **Step 2: Run test to verify it fails**

Run: `CGO_ENABLED=1 go test -tags sqlite_fts5 ./internal/query/ -run TestHistory`
Expected: FAIL -- `undefined: (*Querier).History`.

- [ ] **Step 3: Write minimal implementation**

```go
// History returns the commits that touched a symbol's current line range, newest
// first. `git log -L` is exact about this where a whole-file log is not: it
// answers "why is this code the way it is" rather than "what else changed nearby".
// Verified invocation:
//   git log --no-merges -n <limit> --format=%H%x00%an%x00%aI%x00%s -L <start>,<end>:<file> -s
func (q *Querier) History(name string, limit int) ([]SymbolCommit, error) {
	if limit <= 0 {
		limit = 10
	}
	spans, err := q.Span(name)
	if err != nil {
		return nil, err
	}
	var out []SymbolCommit
	for _, s := range spans {
		args := []string{"-C", q.root, "log", "--no-merges", "-n", strconv.Itoa(limit),
			"--format=%H%x00%an%x00%aI%x00%s",
			fmt.Sprintf("-L%d,%d:%s", s.LineStart, s.LineEnd, s.File), "-s"}
		body, err := exec.Command("git", args...).Output()
		if err != nil {
			continue // not a git repository, or the path is untracked
		}
		for _, line := range strings.Split(strings.TrimSpace(string(body)), "\n") {
			f := strings.Split(line, "\x00")
			if len(f) != 4 {
				continue
			}
			out = append(out, SymbolCommit{
				Commit: f[0][:min(12, len(f[0]))], Author: f[1], Date: f[2], Subject: f[3], File: s.File,
			})
		}
	}
	return out, nil
}
```

`q.root` must be the workspace root. If `Querier` does not already carry it, pass
it in the same way `definition.go` obtains the root for reading files, rather than
adding a new field. Follow the existing `exec.Command("git", ...)` precedent in
`internal/doctor/doctor.go:504` and `internal/cli/changed.go:46`.

Register the command:

```go
func newHistoryCmd() *cobra.Command {
	return newQueryCmd("history <name>", "Commits that touched a symbol: why the code is the way it is", false, cobra.ExactArgs(1),
		func(_ context.Context, q *query.Querier, a []string) (any, error) { return q.History(a[0], 10) })
}
```

- [ ] **Step 4: Run tests to verify they pass**

Run: `CGO_ENABLED=1 go test -tags sqlite_fts5 ./internal/query/ ./internal/cli/`
Expected: PASS.

- [ ] **Step 5: Smoke test against real history**

```bash
./bin/prowl-agent history ensureFresh
```

Expected: at least the commit `fix: work on large repositories, and make semantic search actually retrieve` and the older `feat(application): make project generations atomic`.

- [ ] **Step 6: Commit**

```bash
git add internal/query internal/cli
git commit -m "feat(history): report the commits that touched a symbol"
```

---

## Final verification

- [ ] **Full suite, vet, format**

```bash
cd /home/nero/Work/prowl-agent
gofmt -l internal/ cmd/
CGO_ENABLED=1 go vet -tags sqlite_fts5 ./...
CGO_ENABLED=1 go test -count=1 -tags sqlite_fts5 ./...
```

Expected: no output from `gofmt`/`vet`, all packages `ok`.

- [ ] **Real-corpus regression, all constraints at once**

```bash
cd /tmp/prowl-scale/hermes && rm -rf .prowl
time /path/to/prowl-agent init --no-input --integrations none   # C2: under ~60 s
/path/to/prowl-agent status | grep -E "Files|Semantic"          # fully built
time /path/to/prowl-agent search "keep secrets out of the log file" >/dev/null  # C3: under ~1 s
/path/to/prowl-agent search "keep secrets out of the log file" --format json \
  | jq -r 'to_entries[] | select(.value.file|test("redact")) | "rank \(.key+1)"'
/path/to/prowl-agent doctor --format json | jq '[.findings[]|select(.kind=="hardcoded_secret")]|length'
/path/to/prowl-agent span load_credentials
/path/to/prowl-agent history load_credentials
```

- [ ] **Update `CHANGELOG.md`** under `## [Unreleased]`, one entry per phase, stating the measured before/after (absent from 50 -> ranked; secret emitted -> masked).

- [ ] **Land it**: push `unstable` (bumps the patch, publishes `preview`), then merge to `main` when ready to ship (publishes `vX.Y.Z` and `stable`). See `docs/VERSIONING.md`.

---

## Self-review

**Spec coverage.** R1 -> Tasks 4,5,6. R2 -> Task 7. R3 -> Task 8. R4 -> Task 9. R5 -> Tasks 1,2,3. C1 satisfied: no dependency or model is added anywhere. C2 has an explicit measurement gate in Task 2 Step 5 and final verification. C3 gated in Task 6 Step 5. C4 is the design of Task 2 (masking in `mapResult`, before rows are written). C5 is addressed by the fusion order in Task 6 Step 3. C6 is Task 7 Step 5.

**Placeholders.** Three tasks deliberately defer to existing in-repo helpers rather than inventing names: Task 3 reuses `doctor_test.go`'s arrangement helper, Task 6 defines `mkDocFixture` in-file, and Tasks 8/9 add `indexedAt` beside the existing `indexed`. Each says so explicitly. Task 8 Step 1's second test and Task 3's helper names are the two thinnest spots; an executor should write them from the fixture style already in those files. Everything else carries real code.

**Type consistency.** `redact.Text`/`redact.Mask` (Task 1) are consumed unchanged in Tasks 2 and 3. `extract.Symbol.Doc` (Task 4) feeds `store.Symbol.Doc` (Task 5), which feeds `SearchDocs`/`ChunksByDocMatch` (Tasks 5,6) and `OutlineSymbol.Doc` (Task 7). `extract.DocSentence` is defined in Task 4 and used in Task 7. `SymbolSpan` (Task 8) is consumed by `History` (Task 9). `fuseRRF` changes signature once, in Task 6, and the old two-list form is deleted there.

**Known risk.** Task 5 bumps `SchemaVersion` to 4, forcing every existing index to rebuild on first use after upgrade. That is already the designed upgrade path (`docs/VERSIONING.md`), and Phase 1 of this plan also changes stored content, so both land in one rebuild if shipped together.
