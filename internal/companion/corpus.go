package companion

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
)

// Document kinds in an evaluation corpus.
const (
	KindCode     = "code"
	KindProse    = "prose"
	KindMemory   = "memory"
	KindResearch = "research"
)

// Doc is one retrievable document.
type Doc struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
	Text string `json:"text"`
}

// Query is one labeled query: Relevant lists the IDs of the documents a
// correct ranking puts first.
type Query struct {
	ID       string   `json:"id"`
	Kind     string   `json:"kind"`
	Text     string   `json:"text"`
	Relevant []string `json:"relevant"`
}

// Corpus is a labeled retrieval set.
type Corpus struct {
	Name    string  `json:"name"`
	Docs    []Doc   `json:"docs"`
	Queries []Query `json:"queries"`
}

// maxCorpusBytes bounds a corpus file read by LoadCorpus.
const maxCorpusBytes = 8 << 20

// LoadCorpus decodes and validates a JSON corpus of at most 8 MiB.
func LoadCorpus(r io.Reader) (Corpus, error) {
	var c Corpus
	raw, err := io.ReadAll(io.LimitReader(r, maxCorpusBytes+1))
	if err != nil {
		return c, err
	}
	if len(raw) > maxCorpusBytes {
		return c, fmt.Errorf("corpus exceeds %d bytes", maxCorpusBytes)
	}
	if err := json.Unmarshal(raw, &c); err != nil {
		return c, fmt.Errorf("corpus: %w", err)
	}
	return c, c.Validate()
}

// Validate checks IDs are unique and non-empty and every relevance label
// names a document.
func (c Corpus) Validate() error {
	if len(c.Docs) == 0 || len(c.Queries) == 0 {
		return errors.New("corpus needs at least one document and one query")
	}
	docs := make(map[string]bool, len(c.Docs))
	for _, d := range c.Docs {
		if d.ID == "" || docs[d.ID] {
			return fmt.Errorf("corpus: empty or duplicate document id %q", d.ID)
		}
		docs[d.ID] = true
	}
	queries := make(map[string]bool, len(c.Queries))
	for _, q := range c.Queries {
		if q.ID == "" || queries[q.ID] {
			return fmt.Errorf("corpus: empty or duplicate query id %q", q.ID)
		}
		queries[q.ID] = true
		if len(q.Relevant) == 0 {
			return fmt.Errorf("corpus: query %s has no relevant documents", q.ID)
		}
		for _, id := range q.Relevant {
			if !docs[id] {
				return fmt.Errorf("corpus: query %s labels unknown document %q", q.ID, id)
			}
		}
	}
	return nil
}

// Digest is the SHA-256 of the corpus's canonical JSON, so a report names the
// exact data it measured.
func (c Corpus) Digest() string {
	data, _ := json.Marshal(c)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// Kinds returns the distinct query kinds in first-seen order.
func (c Corpus) Kinds() []string {
	var kinds []string
	for _, q := range c.Queries {
		if !slices.Contains(kinds, q.Kind) {
			kinds = append(kinds, q.Kind)
		}
	}
	return kinds
}

// BuiltinCorpus is a small, hand-written retrieval set mixing source code,
// project prose, and agent memory notes, with paraphrased queries that share
// few words with their targets. It was written for this evaluation (no
// external data), so its numbers compare models against each other on Prowl's
// own mix; they are not a benchmark of general model quality.
func BuiltinCorpus() Corpus {
	docs := append(slices.Clone(builtinDocs), efficiencyResearchDocs...)
	queries := append(slices.Clone(builtinQueries), efficiencyResearchQueries...)
	for i := range queries {
		queries[i].Relevant = slices.Clone(queries[i].Relevant)
	}
	return Corpus{Name: "prowl-companion-mini-v2", Docs: docs, Queries: queries}
}

var builtinDocs = []Doc{
	{ID: "c01", Kind: KindCode, Text: `// Retry calls fn up to attempts times, sleeping base*2^n plus random jitter
// between tries, and stops early when ctx is cancelled.
func Retry(ctx context.Context, attempts int, base time.Duration, fn func() error) error {
	var err error
	for n := 0; n < attempts; n++ {
		if err = fn(); err == nil {
			return nil
		}
		wait := base<<n + time.Duration(rand.Int63n(int64(base)))
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
	}
	return err
}`},
	{ID: "c02", Kind: KindCode, Text: `def slugify(title: str) -> str:
    """Lowercase the title and collapse every run of non-alphanumerics into one hyphen."""
    out = re.sub(r"[^a-z0-9]+", "-", title.lower())
    return out.strip("-") or "untitled"`},
	{ID: "c03", Kind: KindCode, Text: `type lru struct {
	cap   int
	order *list.List
	items map[string]*list.Element
}

func (c *lru) Put(key string, val any) {
	if e, ok := c.items[key]; ok {
		c.order.MoveToFront(e)
		e.Value.(*pair).val = val
		return
	}
	c.items[key] = c.order.PushFront(&pair{key, val})
	if c.order.Len() > c.cap {
		oldest := c.order.Back()
		c.order.Remove(oldest)
		delete(c.items, oldest.Value.(*pair).key)
	}
}`},
	{ID: "c04", Kind: KindCode, Text: `export function debounce<T extends unknown[]>(fn: (...args: T) => void, wait: number) {
  let timer: ReturnType<typeof setTimeout> | undefined;
  return (...args: T) => {
    clearTimeout(timer);
    timer = setTimeout(() => fn(...args), wait);
  };
}`},
	{ID: "c05", Kind: KindCode, Text: `func verifySHA256(path, want string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != want {
		return fmt.Errorf("digest %s, expected %s", got, want)
	}
	return nil
}`},
	{ID: "c06", Kind: KindCode, Text: `#!/bin/sh
set -eu
stamp=$(date +%Y%m%d)
tar -czf "/var/backups/site-$stamp.tar.gz" /srv/site
ls -1t /var/backups/site-*.tar.gz | tail -n +8 | xargs -r rm --`},
	{ID: "c07", Kind: KindCode, Text: `func (l *Limiter) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ip, _, _ := net.SplitHostPort(r.RemoteAddr)
		if !l.bucket(ip).Allow() {
			http.Error(w, "slow down", http.StatusTooManyRequests)
			return
		}
		next.ServeHTTP(w, r)
	})
}`},
	{ID: "c08", Kind: KindCode, Text: `def totals_by_month(path):
    sums = defaultdict(Decimal)
    with open(path, newline="") as fh:
        for row in csv.DictReader(fh):
            month = row["date"][:7]
            sums[month] += Decimal(row["amount"])
    return dict(sorted(sums.items()))`},
	{ID: "c09", Kind: KindCode, Text: `err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
	if err != nil {
		return err
	}
	if d.IsDir() && p != root && strings.HasPrefix(d.Name(), ".") {
		return filepath.SkipDir
	}
	if !d.IsDir() {
		files = append(files, p)
	}
	return nil
})`},
	{ID: "c10", Kind: KindCode, Text: `fn levenshtein(a: &str, b: &str) -> usize {
    let b: Vec<char> = b.chars().collect();
    let mut prev: Vec<usize> = (0..=b.len()).collect();
    for (i, ca) in a.chars().enumerate() {
        let mut cur = vec![i + 1];
        for (j, cb) in b.iter().enumerate() {
            let cost = if ca == *cb { 0 } else { 1 };
            cur.push((prev[j] + cost).min(prev[j + 1] + 1).min(cur[j] + 1));
        }
        prev = cur;
    }
    prev[b.len()]
}`},

	{ID: "p01", Kind: KindProse, Text: `Installation. The release is one statically linked executable. Copy it to any directory on your PATH and run it; there is no daemon to start, no database server, and nothing else to set up.`},
	{ID: "p02", Kind: KindProse, Text: `Configuration precedence. Command-line flags override environment variables, environment variables override the project file, and the project file overrides the per-user global file. The first source that sets a key decides it.`},
	{ID: "p03", Kind: KindProse, Text: `Privacy. The program sends no analytics or telemetry. It opens a network connection only when you explicitly run the update command, and that request carries no information about your projects.`},
	{ID: "p04", Kind: KindProse, Text: `Troubleshooting slow indexing. Scans over NFS, SMB, or other remote filesystems are dominated by metadata round trips. Exclude large vendored folders such as node_modules and build output, or index a local clone instead.`},
	{ID: "p05", Kind: KindProse, Text: `Release process. A maintainer tags the commit, continuous integration builds every platform artifact, and a checksums file is uploaded next to the binaries before the release notes are published.`},
	{ID: "p06", Kind: KindProse, Text: `Contributing. Keep each change small and focused, include tests that fail without it, describe the motivation in the description, and make sure the linters pass locally before asking for review.`},
	{ID: "p07", Kind: KindProse, Text: `Architecture. The indexer writes parsed symbols into a SQLite database and publishes a new generation atomically; readers always answer from the last published snapshot, so a query never observes a half-written index.`},
	{ID: "p08", Kind: KindProse, Text: `Terminal interface keys. Use j and k to move through results, slash to filter, enter to open the selection, and q or escape to leave the interface and return to the shell.`},
	{ID: "p09", Kind: KindProse, Text: `Uninstalling. Delete the executable from your PATH, then remove the data directory under ~/.local/share and the configuration under ~/.config. No other files are created anywhere on the system.`},
	{ID: "p10", Kind: KindProse, Text: `License. The project is released under the MIT license, which permits use in proprietary and paid software provided the copyright notice is kept. Bundled third-party components list their own terms in NOTICE.`},

	{ID: "m01", Kind: KindMemory, Text: `Decision: the store runs SQLite in WAL journal mode. With the default rollback journal, readers blocked for the whole duration of a reindex write; WAL lets queries keep reading the old snapshot.`},
	{ID: "m02", Kind: KindMemory, Text: `Gotcha: on macOS the default APFS volume is case-insensitive, so Foo.go and foo.go resolved to one file and the index listed it twice. Paths are now normalized before insertion.`},
	{ID: "m03", Kind: KindMemory, Text: `Preference: the owner wants short imperative commit subjects, no emoji, no co-author trailers, and a bullet body only when the change needs explanation.`},
	{ID: "m04", Kind: KindMemory, Text: `Incident: the pipeline began returning 401 on publish after the registry token was rotated. Fix was updating the secret in the CI vault; the workflow itself was unchanged.`},
	{ID: "m05", Kind: KindMemory, Text: `Convention: every parser keeps its tests next to it in a _test.go file and compares against golden output stored under testdata; regenerate goldens with the update flag.`},
	{ID: "m06", Kind: KindMemory, Text: `Decision: Windows on ARM64 artifacts are dropped from the release matrix until a native runner exists, because emulated builds were too slow and untested.`},
	{ID: "m07", Kind: KindMemory, Text: `Gotcha: the Kotlin grammar overflows its stack on extremely long string literals. Files above one megabyte are skipped for that language and reported as unparsed.`},
	{ID: "m08", Kind: KindMemory, Text: `Fact: staging Postgres is reached through pgbouncer at db-staging.internal on port 6432; direct connections to 5432 are firewalled.`},
	{ID: "m09", Kind: KindMemory, Text: `Preference: durations shown to people are rendered compactly like 3m20s or 450ms, never as raw nanosecond integers or floating seconds.`},
	{ID: "m10", Kind: KindMemory, Text: `Lesson: an intermittently failing assertion came from ranging over a Go map, whose order is randomized. Sort the keys before comparing output.`},
}

var builtinQueries = []Query{
	{ID: "qc01", Kind: KindCode, Text: "try a failing operation again with growing delays", Relevant: []string{"c01"}},
	{ID: "qc02", Kind: KindCode, Text: "make a url friendly identifier from a heading", Relevant: []string{"c02"}},
	{ID: "qc03", Kind: KindCode, Text: "evict the least recently used entry when the cache is full", Relevant: []string{"c03"}},
	{ID: "qc04", Kind: KindCode, Text: "only call the handler after the user stops typing", Relevant: []string{"c04"}},
	{ID: "qc05", Kind: KindCode, Text: "check a downloaded file against its expected checksum", Relevant: []string{"c05"}},
	{ID: "qc06", Kind: KindCode, Text: "keep just the latest week of archives and delete older ones", Relevant: []string{"c06"}},
	{ID: "qc07", Kind: KindCode, Text: "throttle how many requests one client address can send", Relevant: []string{"c07"}},
	{ID: "qc08", Kind: KindCode, Text: "sum payments per month from a spreadsheet export", Relevant: []string{"c08"}},
	{ID: "qc09", Kind: KindCode, Text: "list files recursively but ignore dot folders", Relevant: []string{"c09"}},
	{ID: "qc10", Kind: KindCode, Text: "minimum number of single character edits between two words", Relevant: []string{"c10"}},

	{ID: "qp01", Kind: KindProse, Text: "does it need a background service running", Relevant: []string{"p01"}},
	{ID: "qp02", Kind: KindProse, Text: "which value wins when an option is set in several places", Relevant: []string{"p02"}},
	{ID: "qp03", Kind: KindProse, Text: "does the tool phone home or collect usage data", Relevant: []string{"p03"}},
	{ID: "qp04", Kind: KindProse, Text: "scanning is very slow on a network share", Relevant: []string{"p04"}},
	{ID: "qp05", Kind: KindProse, Text: "how are new versions shipped", Relevant: []string{"p05"}},
	{ID: "qp06", Kind: KindProse, Text: "what is expected before submitting a pull request", Relevant: []string{"p06"}},
	{ID: "qp07", Kind: KindProse, Text: "can a search see a partially updated index", Relevant: []string{"p07"}},
	{ID: "qp08", Kind: KindProse, Text: "how do I exit the text user interface", Relevant: []string{"p08"}},
	{ID: "qp09", Kind: KindProse, Text: "completely remove the program from my computer", Relevant: []string{"p09"}},
	{ID: "qp10", Kind: KindProse, Text: "am I allowed to use it in a commercial closed source product", Relevant: []string{"p10"}},

	{ID: "qm01", Kind: KindMemory, Text: "why don't queries stall while reindexing", Relevant: []string{"m01"}},
	{ID: "qm02", Kind: KindMemory, Text: "duplicate files showing up on a mac", Relevant: []string{"m02"}},
	{ID: "qm03", Kind: KindMemory, Text: "how should I phrase commit messages for this owner", Relevant: []string{"m03"}},
	{ID: "qm04", Kind: KindMemory, Text: "CI suddenly fails with unauthorized errors when publishing", Relevant: []string{"m04"}},
	{ID: "qm05", Kind: KindMemory, Text: "where do parser fixtures and expected outputs live", Relevant: []string{"m05"}},
	{ID: "qm06", Kind: KindMemory, Text: "do we release binaries for arm windows machines", Relevant: []string{"m06"}},
	{ID: "qm07", Kind: KindMemory, Text: "kotlin source makes the parser crash", Relevant: []string{"m07"}},
	{ID: "qm08", Kind: KindMemory, Text: "what host and port is the staging database", Relevant: []string{"m08"}},
	{ID: "qm09", Kind: KindMemory, Text: "how should elapsed time appear in command output", Relevant: []string{"m09"}},
	{ID: "qm10", Kind: KindMemory, Text: "a test passes and fails at random", Relevant: []string{"m10"}},
}
