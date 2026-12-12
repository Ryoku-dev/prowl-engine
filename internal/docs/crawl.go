package docs

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/neur0map/prowl/internal/netpolicy"
)

const (
	defaultUserAgent = "prowl-docs/1 (+https://github.com/neur0map/prowl-engine)"
	maxPageBytes     = 4 << 20
)

// ErrIncomplete means a configured crawl scope or budget was exhausted.
// Strict crawls preserve old output; AllowPartial may publish explicitly labeled
// completed pages, but never promotes transport, policy or corruption failures.
var ErrIncomplete = errors.New("documentation crawl incomplete")

// CrawlConfig bounds every request, including robots, discovery and redirects.
// Selectors accept tag/#id/.class compounds and descendant chains, in priority
// order. No match falls back to the built-in documentation theme selectors.
type CrawlConfig struct {
	Start          *url.URL
	OutputDir      string
	QuarantineDir  string
	MaxDepth       int
	MaxPages       int
	Rate           float64
	UserAgent      string
	SamePathPrefix bool
	NoLLMS         bool
	Progress       func(pages, quarantined int, current string)
	Policy         netpolicy.Policy
	MaxBytes       int64
	MaxDuration    time.Duration
	MaxFrontier    int
	MaxRequests    int
	MaxSitemaps    int
	Selectors      []string
	AllowPartial   bool
}

// CrawlStats describes coverage of the requested crawl, not factual authority.
// Pending is a lower bound: discovery may stop before all links are enumerated.
type CrawlStats struct {
	Pages       int    `json:"pages"`
	Quarantined int    `json:"quarantined"`
	Requests    int    `json:"requests"`
	Bytes       int64  `json:"bytes"`
	Complete    bool   `json:"complete"`
	Reason      string `json:"reason,omitempty"`
	Frontier    int    `json:"frontier"`
	Pending     int    `json:"pending"`
}

func (c *CrawlConfig) applyDefaults() {
	if c.MaxDepth <= 0 {
		c.MaxDepth = 3
	}
	if c.MaxPages <= 0 {
		c.MaxPages = 200
	}
	if c.Rate <= 0 {
		c.Rate = 5
	}
	if c.UserAgent == "" {
		c.UserAgent = defaultUserAgent
	}
	if c.MaxBytes <= 0 {
		c.MaxBytes = 64 << 20
	}
	if c.MaxDuration <= 0 {
		c.MaxDuration = 2 * time.Minute
	}
	if c.MaxFrontier <= 0 {
		c.MaxFrontier = 4096
	}
	if c.MaxRequests <= 0 {
		c.MaxRequests = 664
	}
	if c.MaxSitemaps <= 0 {
		c.MaxSitemaps = 32
	}
}

// Crawl performs a same-origin crawl. All content remains untrusted; heuristic
// flags quarantine some suspicious pages but cannot certify other pages safe.
// Strict crawls preserve existing output on any incomplete or failed refresh.
func Crawl(ctx context.Context, cfg CrawlConfig) (stats CrawlStats, err error) {
	cfg.applyDefaults()
	if cfg.Start == nil || cfg.OutputDir == "" {
		return stats, fmt.Errorf("crawl requires a start URL and output directory")
	}
	cfg.OutputDir, err = filepath.Abs(cfg.OutputDir)
	if err != nil {
		return stats, err
	}
	if cfg.QuarantineDir != "" {
		cfg.QuarantineDir, err = filepath.Abs(cfg.QuarantineDir)
		if err != nil {
			return stats, err
		}
		if cfg.OutputDir == cfg.QuarantineDir || strings.HasPrefix(cfg.OutputDir, cfg.QuarantineDir+string(filepath.Separator)) || strings.HasPrefix(cfg.QuarantineDir, cfg.OutputDir+string(filepath.Separator)) {
			return stats, fmt.Errorf("crawl output and quarantine directories must be disjoint")
		}
	}
	for _, selector := range cfg.Selectors {
		if _, err := parseSelector(selector); err != nil {
			return stats, err
		}
	}
	canonical, err := netpolicy.CanonicalURL(cfg.Start)
	if err != nil {
		return stats, err
	}
	cfg.Start, err = url.Parse(canonical)
	if err != nil {
		return stats, err
	}
	ctx, cancel := context.WithTimeout(ctx, cfg.MaxDuration)
	defer cancel()
	if err := netpolicy.ValidateURL(ctx, cfg.Start, cfg.Policy); err != nil {
		return stats, err
	}
	unlock, err := lockCorpus(ctx, filepath.Clean(cfg.OutputDir)+".crawl-lock", true)
	if err != nil {
		return stats, err
	}
	defer unlock()
	original := cfg
	cfg.OutputDir, err = siblingStage(original.OutputDir)
	if err != nil {
		return stats, err
	}
	defer os.RemoveAll(cfg.OutputDir)
	if original.QuarantineDir != "" {
		cfg.QuarantineDir, err = siblingStage(original.QuarantineDir)
		if err != nil {
			return stats, err
		}
		defer os.RemoveAll(cfg.QuarantineDir)
	}
	session, err := newCrawlSession(ctx, cfg, original.OutputDir)
	if err != nil {
		return stats, err
	}
	defer session.client.CloseIdleConnections()
	defer func() {
		stats.Requests = session.requests
		stats.Bytes = session.bytes
		stats.Frontier = len(session.frontier)
		if err != nil {
			stats.Complete = false
			stats.Reason = err.Error()
		}
	}()
	robots, sitemapURLs, err := session.robots()
	if err != nil {
		return stats, err
	}
	session.interval = max(session.interval, robots.delay)
	if robots.delay > 0 {
		session.next = maxTime(session.next, time.Now().Add(robots.delay))
	}
	type item struct {
		u     *url.URL
		depth int
	}
	queue := make([]item, 0)
	scheduled := make(map[string]bool)
	examined, rejected := 0, 0
	defer func() {
		stats.Pending = max(0, len(queue)-examined) + rejected
		if !cfg.AllowPartial || !errors.Is(err, ErrIncomplete) || stats.Pages == 0 || ctx.Err() != nil {
			return
		}
		stats.Complete = false
		stats.Reason = err.Error()
		if saveErr := session.saveCache(); saveErr != nil {
			err = saveErr
			return
		}
		if publishErr := publishCrawl(original, cfg); publishErr != nil {
			err = publishErr
			return
		}
		err = nil
	}()
	add := func(raw string, depth int) error {
		u, err := url.Parse(raw)
		if err != nil {
			return nil
		}
		key, err := netpolicy.CanonicalURL(u)
		if err != nil {
			return nil
		}
		u, err = url.Parse(key)
		if err != nil {
			return err
		}
		if !session.inScope(u) || (cfg.SamePathPrefix && !underPrefix(u.Path, strings.TrimSuffix(cfg.Start.Path, "/"))) || scheduled[key] || robots.disallowed(u.EscapedPath()) {
			return nil
		}
		if depth > cfg.MaxDepth {
			rejected++
			return fmt.Errorf("%w: depth limit %d", ErrIncomplete, cfg.MaxDepth)
		}
		if err := session.reserve(key); err != nil {
			rejected++
			return err
		}
		scheduled[key] = true
		queue = append(queue, item{u, depth})
		return nil
	}
	if !cfg.NoLLMS {
		full, links, err := session.llms(robots)
		if err != nil {
			return stats, err
		}
		if full != nil {
			if err := writeDocument(cfg.OutputDir, full); err != nil {
				return stats, err
			}
			stats.Pages = 1
			if err := session.saveCache(); err != nil {
				return stats, err
			}
			if err := ctx.Err(); err != nil {
				return stats, err
			}
			if err := publishCrawl(original, cfg); err != nil {
				return stats, err
			}
			stats.Complete = true
			return stats, nil
		}
		for _, link := range links {
			if err := add(link, 0); err != nil {
				return stats, err
			}
		}
	}
	if err := add(cfg.Start.String(), 0); err != nil {
		return stats, err
	}
	if err := session.sitemaps(sitemapURLs, robots, func(raw string) error { return add(raw, 0) }); err != nil {
		return stats, err
	}
	for head := 0; head < len(queue); head++ {
		if err := ctx.Err(); err != nil {
			return stats, err
		}
		if stats.Pages+stats.Quarantined >= cfg.MaxPages {
			return stats, fmt.Errorf("%w: page limit %d", ErrIncomplete, cfg.MaxPages)
		}
		cur := queue[head]
		body, meta, status, err := session.get(cur.u, false)
		if err != nil {
			return stats, err
		}
		if status != 200 {
			return stats, fmt.Errorf("page %s: HTTP %d", cur.u, status)
		}
		examined++
		if !strings.Contains(meta.ContentType, "text/html") && !strings.Contains(meta.ContentType, "application/xhtml+xml") {
			continue
		}
		base, err := url.Parse(meta.FinalURL)
		if err != nil {
			return stats, err
		}
		d, err := extractHTML(body, base, cfg.Selectors)
		if err != nil {
			return stats, err
		}
		if strings.TrimSpace(d.Markdown) == "" {
			continue
		}
		// Requested identity remains stable across same-origin redirects.
		d.URL = cur.u.String()
		if looksLikeInjection(d.Markdown) {
			if cfg.QuarantineDir != "" {
				if err := writeDocument(cfg.QuarantineDir, &d); err != nil {
					return stats, err
				}
			}
			stats.Quarantined++
		} else {
			if err := writeDocument(cfg.OutputDir, &d); err != nil {
				return stats, err
			}
			stats.Pages++
		}
		if cfg.Progress != nil {
			cfg.Progress(stats.Pages, stats.Quarantined, d.URL)
		}
		for _, link := range d.Links {
			if err := add(link, cur.depth+1); err != nil {
				return stats, err
			}
		}
	}
	if stats.Pages == 0 {
		return stats, fmt.Errorf("no indexable documentation pages (quarantined %d)", stats.Quarantined)
	}
	if err := session.saveCache(); err != nil {
		return stats, err
	}
	if err := ctx.Err(); err != nil {
		return stats, err
	}
	if err := publishCrawl(original, cfg); err != nil {
		return stats, err
	}
	stats.Complete = true
	return stats, nil
}

func underPrefix(p, prefix string) bool {
	return prefix == "" || p == prefix || strings.HasPrefix(p, prefix+"/")
}

func writeDocument(baseDir string, d *Document) error {
	u, err := url.Parse(d.URL)
	if err != nil {
		return err
	}
	rel := urlToRelPath(u)
	if rel == "." || filepath.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return os.ErrInvalid
	}
	if err := os.MkdirAll(baseDir, 0o700); err != nil {
		return err
	}
	root, err := os.OpenRoot(baseDir)
	if err != nil {
		return err
	}
	defer root.Close()
	if err := root.MkdirAll(filepath.Dir(rel), 0o700); err != nil {
		return err
	}
	var b strings.Builder
	b.WriteString("---\ntitle: " + yamlString(d.Title) + "\nsource_url: " + yamlString(d.URL) + "\ntrust: external-untrusted\ncontent_hash: " + yamlString(d.ContentHash) + "\n")
	if looksLikeInjection(d.Markdown) {
		b.WriteString("quarantined: true\n")
	}
	b.WriteString("---\n\n" + d.Markdown + "\n")
	return root.WriteFile(rel, []byte(b.String()), 0o600)
}

// urlToRelPath gives every canonical URL its own collision-resistant filename,
// including query variants, trailing slashes and HTML/Markdown path aliases.
// No server-controlled path component is used as a filesystem component.
func urlToRelPath(u *url.URL) string {
	return filepath.Join("by-url", fmt.Sprintf("%x.md", sha256.Sum256([]byte(u.String()))))
}

func yamlString(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < 32 || r == 127 {
			return ' '
		}
		return r
	}, s)
	s = strings.ReplaceAll(s, "\\", "\\\\")
	s = strings.ReplaceAll(s, "\"", "\\\"")
	return "\"" + strings.TrimSpace(s) + "\""
}

func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}
