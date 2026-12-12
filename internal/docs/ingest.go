package docs

import (
	stdctx "context"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	contextpacket "github.com/neur0map/prowl/internal/context"
	"github.com/neur0map/prowl/internal/index"
	"github.com/neur0map/prowl/internal/netpolicy"
	"github.com/neur0map/prowl/internal/store"
)

// AddResult summarizes an ingest.
type AddResult struct {
	Source   Source
	Indexed  int
	Coverage CrawlStats
}

var docExts = map[string]bool{".md": true, ".mdx": true, ".markdown": true}

// AddRemote refreshes a source in an unpublished generation. Pages, validators,
// manifest and index become visible together; any failure retains the old set.
func AddRemote(ctx stdctx.Context, home, name string, u *url.URL, cfg CrawlConfig) (AddResult, error) {
	cfg.applyDefaults()
	ctx, cancel := stdctx.WithTimeout(ctx, cfg.MaxDuration)
	defer cancel()
	if u == nil {
		return AddResult{}, fmt.Errorf("remote documentation requires a URL")
	}
	canonical, err := netpolicy.CanonicalURL(u)
	if err != nil {
		return AddResult{}, err
	}
	u, err = url.Parse(canonical)
	if err != nil {
		return AddResult{}, err
	}
	if name == "" {
		name = u.Host
	}
	unlock, err := lockHome(ctx, home, true)
	if err != nil {
		return AddResult{}, err
	}
	defer unlock()
	stage, previous, err := stageGeneration(ctx, home)
	if err != nil {
		return AddResult{}, err
	}
	published := false
	defer func() {
		if !published {
			_ = os.RemoveAll(stage)
		}
	}()
	m, err := loadManifestAt(stage)
	if err != nil {
		return AddResult{}, err
	}
	slug := Slug(name)
	if err := checkSourceSlug(m, name, slug); err != nil {
		return AddResult{}, err
	}
	cfg.Start = u
	cfg.OutputDir = filepath.Join(sourcesDir(stage), slug)
	cfg.QuarantineDir = filepath.Join(quarantineDir(stage), slug)
	stats, err := Crawl(ctx, cfg)
	if err != nil {
		return AddResult{Coverage: stats}, err
	}
	src := Source{Name: name, Slug: slug, URL: canonical, AddedAt: time.Now().UTC().Format(time.RFC3339), Pages: stats.Pages, Quarantined: stats.Quarantined, Coverage: stats}
	m.Upsert(src)
	if err := m.saveAt(stage); err != nil {
		return AddResult{}, err
	}
	if err := reindex(ctx, stage); err != nil {
		return AddResult{}, err
	}
	if err := publishGeneration(ctx, home, stage, previous); err != nil {
		return AddResult{}, err
	}
	published = true
	return AddResult{Source: src, Indexed: stats.Pages, Coverage: stats}, nil
}

// AddLocal stages an explicitly selected Markdown tree, then atomically
// publishes it with the manifest and complete index. Symlinks are not followed.
func AddLocal(ctx stdctx.Context, home, name, srcPath string) (AddResult, error) {
	abs, err := filepath.Abs(srcPath)
	if err != nil {
		return AddResult{}, err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return AddResult{}, err
	}
	if !info.IsDir() {
		return AddResult{}, fmt.Errorf("%s is not a directory", srcPath)
	}
	if name == "" {
		name = filepath.Base(abs)
	}
	unlock, err := lockHome(ctx, home, true)
	if err != nil {
		return AddResult{}, err
	}
	defer unlock()
	stage, previous, err := stageGeneration(ctx, home)
	if err != nil {
		return AddResult{}, err
	}
	published := false
	defer func() {
		if !published {
			_ = os.RemoveAll(stage)
		}
	}()
	m, err := loadManifestAt(stage)
	if err != nil {
		return AddResult{}, err
	}
	slug := Slug(name)
	if err := checkSourceSlug(m, name, slug); err != nil {
		return AddResult{}, err
	}
	out := filepath.Join(sourcesDir(stage), slug)
	if err := os.RemoveAll(out); err != nil {
		return AddResult{}, err
	}
	if err := os.RemoveAll(filepath.Join(quarantineDir(stage), slug)); err != nil {
		return AddResult{}, err
	}
	n, quarantined, err := copyMarkdownTree(ctx, abs, out)
	if err != nil {
		return AddResult{}, err
	}
	if n == 0 {
		return AddResult{}, fmt.Errorf("no indexable Markdown files under %s", srcPath)
	}
	coverage := CrawlStats{Pages: n, Quarantined: quarantined, Complete: true}
	src := Source{Name: name, Slug: slug, Path: abs, AddedAt: time.Now().UTC().Format(time.RFC3339), Pages: n, Quarantined: quarantined, Coverage: coverage}
	m.Upsert(src)
	if err := m.saveAt(stage); err != nil {
		return AddResult{}, err
	}
	if err := reindex(ctx, stage); err != nil {
		return AddResult{}, err
	}
	if err := publishGeneration(ctx, home, stage, previous); err != nil {
		return AddResult{}, err
	}
	published = true
	return AddResult{Source: src, Indexed: n, Coverage: coverage}, nil
}

func checkSourceSlug(m *Manifest, name, slug string) error {
	for _, src := range m.Sources {
		if src.Name != name && src.Slug == slug {
			return fmt.Errorf("source name %q collides with existing source %q", name, src.Name)
		}
	}
	return nil
}

// Remove publishes removal and reindexing together, preserving the old corpus
// if cancellation, indexing or manifest publication fails.
func Remove(ctx stdctx.Context, home, name string) (Source, error) {
	unlock, err := lockHome(ctx, home, true)
	if err != nil {
		return Source{}, err
	}
	defer unlock()
	stage, previous, err := stageGeneration(ctx, home)
	if err != nil {
		return Source{}, err
	}
	published := false
	defer func() {
		if !published {
			_ = os.RemoveAll(stage)
		}
	}()
	m, err := loadManifestAt(stage)
	if err != nil {
		return Source{}, err
	}
	src, ok := m.Remove(name)
	if !ok {
		return Source{}, fmt.Errorf("no such docs source %q", name)
	}
	if err := os.RemoveAll(filepath.Join(sourcesDir(stage), src.Slug)); err != nil {
		return Source{}, err
	}
	if err := os.RemoveAll(filepath.Join(quarantineDir(stage), src.Slug)); err != nil {
		return Source{}, err
	}
	if err := m.saveAt(stage); err != nil {
		return Source{}, err
	}
	if err := reindex(ctx, stage); err != nil {
		return Source{}, err
	}
	if err := publishGeneration(ctx, home, stage, previous); err != nil {
		return Source{}, err
	}
	published = true
	return src, nil
}

// Search pins one complete generation for both indexed retrieval and cited file
// reads. No model is required. Writers cannot replace its source tree mid-read.
func Search(home, question string, budgetTokens int) (contextpacket.Packet, error) {
	unlock, err := lockHome(stdctx.Background(), home, false)
	if err != nil {
		return contextpacket.Packet{}, err
	}
	defer unlock()
	root, err := activeRoot(home)
	if err != nil {
		return contextpacket.Packet{}, err
	}
	if budgetTokens <= 0 {
		budgetTokens = 1800
	}
	s, err := store.OpenReadOnly(stdctx.Background(), storePath(root))
	if err != nil {
		return contextpacket.Packet{}, err
	}
	defer s.Close()
	if err := s.RequirePublishedGeneration(); err != nil {
		return contextpacket.Packet{}, err
	}
	svc := &contextpacket.Service{Store: s, Root: sourcesDir(root)}
	return svc.Search(contextpacket.Request{Question: question, Mode: contextpacket.ModeCompact, BudgetTokens: budgetTokens})
}

func reindex(ctx stdctx.Context, root string) error {
	dir := sourcesDir(root)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	s, err := store.OpenContext(ctx, storePath(root))
	if err != nil {
		return err
	}
	_, indexErr := index.IndexWithOptionsContext(ctx, s, dir, index.Options{Ignore: []string{"**/.http/", "**/.http/**", "**/.fetch.json", "*.crawl-lock"}})
	closeErr := s.Close()
	if indexErr != nil {
		return indexErr
	}
	return closeErr
}

func copyMarkdownTree(ctx stdctx.Context, src, dst string) (copied, quarantined int, err error) {
	root, err := os.OpenRoot(src)
	if err != nil {
		return 0, 0, err
	}
	defer root.Close()
	seen := map[string]bool{}
	err = fs.WalkDir(root.FS(), ".", func(rel string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if d.IsDir() || !d.Type().IsRegular() || !docExts[strings.ToLower(filepath.Ext(rel))] {
			return nil
		}
		f, err := root.Open(rel)
		if err != nil {
			return err
		}
		data, readErr := netpolicy.ReadBody(f, maxPageBytes)
		closeErr := f.Close()
		if readErr != nil {
			return fmt.Errorf("read Markdown %s: %w", rel, readErr)
		}
		if closeErr != nil {
			return closeErr
		}
		if looksLikeInjection(string(data)) {
			quarantined++
			return nil
		}
		rel = strings.TrimSuffix(rel, filepath.Ext(rel)) + ".md"
		if seen[rel] {
			return fmt.Errorf("Markdown destination collision %s", rel)
		}
		seen[rel] = true
		out := filepath.Join(dst, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(out), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(out, data, 0o600); err != nil {
			return err
		}
		copied++
		return nil
	})
	return copied, quarantined, err
}
