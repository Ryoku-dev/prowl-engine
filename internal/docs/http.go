package docs

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/neur0map/prowl/internal/netpolicy"
)

type fetchMetadata struct {
	ETag         string `json:"etag,omitempty"`
	LastModified string `json:"last_modified,omitempty"`
	ContentType  string `json:"content_type"`
	FinalURL     string `json:"final_url"`
	SHA256       string `json:"sha256"`
	FetchedAt    string `json:"fetched_at"`
}

type crawlSession struct {
	ctx             context.Context
	cfg             CrawlConfig
	client          *http.Client
	oldDir          string
	old             map[string]fetchMetadata
	metadata        map[string]fetchMetadata
	requests        int
	bytes           int64
	interval        time.Duration
	next            time.Time
	rules           robotsRules
	optionalSitemap string
	frontier        map[string]bool
}

func newCrawlSession(ctx context.Context, cfg CrawlConfig, oldDir string) (*crawlSession, error) {
	s := &crawlSession{ctx: ctx, cfg: cfg, oldDir: oldDir, old: map[string]fetchMetadata{}, metadata: map[string]fetchMetadata{}, interval: time.Duration(float64(time.Second) / cfg.Rate)}
	f, err := os.Open(filepath.Join(oldDir, ".fetch.json"))
	if err == nil {
		defer f.Close()
		data, err := netpolicy.ReadBody(f, 8<<20)
		if err != nil {
			return nil, fmt.Errorf("read crawler validators: %w", err)
		}
		if err := json.Unmarshal(data, &s.old); err != nil {
			return nil, fmt.Errorf("decode crawler validators: %w", err)
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	policy := cfg.Policy
	policy.SameOrigin = true
	s.client = netpolicy.NewClient(policy)
	s.client.Transport = &crawlTransport{base: s.client.Transport, session: s}
	return s, nil
}

func (s *crawlSession) inScope(u *url.URL) bool {
	return strings.EqualFold(u.Scheme, s.cfg.Start.Scheme) && strings.EqualFold(u.Host, s.cfg.Start.Host) && u.User == nil
}

type crawlTransport struct {
	base    http.RoundTripper
	session *crawlSession
}

func (t *crawlTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	s := t.session
	if s.bytes > s.cfg.MaxBytes {
		return nil, fmt.Errorf("%w: total byte limit %d", ErrIncomplete, s.cfg.MaxBytes)
	}
	if !s.inScope(req.URL) {
		return nil, fmt.Errorf("cross-origin crawl request refused: %s", req.URL.Redacted())
	}
	if s.rules.disallowed(req.URL.EscapedPath()) {
		return nil, fmt.Errorf("robots.txt disallows %s", req.URL.Redacted())
	}
	if s.requests >= s.cfg.MaxRequests {
		return nil, fmt.Errorf("%w: request limit %d", ErrIncomplete, s.cfg.MaxRequests)
	}
	key, err := netpolicy.CanonicalURL(req.URL)
	if err != nil {
		return nil, err
	}
	if err := s.reserve(key); err != nil {
		return nil, err
	}
	if delay := time.Until(s.next); delay > 0 {
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-req.Context().Done():
			return nil, req.Context().Err()
		case <-timer.C:
		}
	}
	if err := req.Context().Err(); err != nil {
		return nil, err
	}
	s.requests++
	s.next = time.Now().Add(s.interval)
	resp, err := t.base.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	resp.Body = &crawlBody{ReadCloser: resp.Body, session: s}
	return resp, nil
}

func (t *crawlTransport) CloseIdleConnections() {
	if closer, ok := t.base.(interface{ CloseIdleConnections() }); ok {
		closer.CloseIdleConnections()
	}
}

type crawlBody struct {
	io.ReadCloser
	session *crawlSession
}

func (b *crawlBody) Read(p []byte) (int, error) {
	remaining := b.session.cfg.MaxBytes - b.session.bytes
	if remaining < 0 {
		return 0, fmt.Errorf("%w: total byte limit %d", ErrIncomplete, b.session.cfg.MaxBytes)
	}
	if int64(len(p)) > remaining+1 {
		p = p[:int(remaining+1)]
	}
	n, err := b.ReadCloser.Read(p)
	b.session.bytes += int64(n)
	if int64(n) > remaining {
		return n, fmt.Errorf("%w: total byte limit %d", ErrIncomplete, b.session.cfg.MaxBytes)
	}
	return n, err
}

func cacheName(rawURL string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(rawURL))) }

// get shares transport, redirect, rate, byte and request limits for every kind
// of resource. A 304 reuses a verified raw body, never a mutable visit ledger.
func (s *crawlSession) get(u *url.URL, optional bool) ([]byte, fetchMetadata, int, error) {
	key, err := netpolicy.CanonicalURL(u)
	if err != nil {
		return nil, fetchMetadata{}, 0, err
	}
	if !s.inScope(u) {
		return nil, fetchMetadata{}, 0, fmt.Errorf("out-of-origin discovery URL %s", u.Redacted())
	}
	req, err := http.NewRequestWithContext(s.ctx, http.MethodGet, key, nil)
	if err != nil {
		return nil, fetchMetadata{}, 0, err
	}
	req.Header.Set("User-Agent", s.cfg.UserAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,text/plain,application/xml,text/xml,*/*;q=0.1")
	previous, known := s.old[key]
	if known {
		if previous.ETag != "" {
			req.Header.Set("If-None-Match", previous.ETag)
		}
		if previous.LastModified != "" {
			req.Header.Set("If-Modified-Since", previous.LastModified)
		}
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, fetchMetadata{}, 0, err
	}
	defer resp.Body.Close()
	meta := fetchMetadata{ETag: resp.Header.Get("ETag"), LastModified: resp.Header.Get("Last-Modified"), ContentType: resp.Header.Get("Content-Type"), FinalURL: resp.Request.URL.String(), FetchedAt: time.Now().UTC().Format(time.RFC3339Nano)}
	var body []byte
	switch resp.StatusCode {
	case http.StatusNotModified:
		if !known {
			return nil, meta, 304, fmt.Errorf("unexpected 304 without cached validators: %s", key)
		}
		meta = previous
		meta.FetchedAt = time.Now().UTC().Format(time.RFC3339Nano)
		if value := resp.Header.Get("ETag"); value != "" {
			meta.ETag = value
		}
		if value := resp.Header.Get("Last-Modified"); value != "" {
			meta.LastModified = value
		}
		f, err := os.Open(filepath.Join(s.oldDir, ".http", cacheName(key)))
		if err != nil {
			return nil, meta, 304, fmt.Errorf("304 body unavailable: %w", err)
		}
		body, err = netpolicy.ReadBody(f, maxPageBytes)
		closeErr := f.Close()
		if err != nil {
			return nil, meta, 304, err
		}
		if closeErr != nil {
			return nil, meta, 304, closeErr
		}
		if fmt.Sprintf("%x", sha256.Sum256(body)) != previous.SHA256 {
			return nil, meta, 304, fmt.Errorf("cached HTTP body hash mismatch")
		}
		if int64(len(body)) > s.cfg.MaxBytes-s.bytes {
			return nil, meta, 304, fmt.Errorf("%w: cached byte limit", ErrIncomplete)
		}
		meta.FinalURL = resp.Request.URL.String()
		s.bytes += int64(len(body))
	case http.StatusOK:
		body, err = netpolicy.ReadBody(resp.Body, maxPageBytes)
		if err != nil {
			return nil, meta, resp.StatusCode, fmt.Errorf("read %s: %w", key, err)
		}
		meta.SHA256 = fmt.Sprintf("%x", sha256.Sum256(body))
	default:
		// Drain only within the same body limits; a chunked error page is not
		// an exemption from the shared byte budget.
		_, readErr := netpolicy.ReadBody(resp.Body, maxPageBytes)
		if optional && (resp.StatusCode == 404 || resp.StatusCode == 410 || resp.StatusCode == 401 || resp.StatusCode == 403) {
			if readErr != nil {
				return nil, meta, resp.StatusCode, readErr
			}
			return nil, meta, resp.StatusCode, nil
		}
		// A failing HTTP status is never eligible for partial publication,
		// even if its error body also exhausts the byte budget.
		if readErr != nil {
			return nil, meta, resp.StatusCode, fmt.Errorf("fetch %s: HTTP %d (body read: %v)", key, resp.StatusCode, readErr)
		}
		return nil, meta, resp.StatusCode, fmt.Errorf("fetch %s: HTTP %d", key, resp.StatusCode)
	}
	if err := os.MkdirAll(filepath.Join(s.cfg.OutputDir, ".http"), 0o700); err != nil {
		return nil, meta, resp.StatusCode, err
	}
	if err := os.WriteFile(filepath.Join(s.cfg.OutputDir, ".http", cacheName(key)), body, 0o600); err != nil {
		return nil, meta, resp.StatusCode, err
	}
	s.metadata[key] = meta
	return body, meta, http.StatusOK, nil
}

func (s *crawlSession) saveCache() error {
	data, err := json.Marshal(s.metadata)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(s.cfg.OutputDir, ".fetch.json"), data, 0o600)
}

// A single discovery ledger bounds pages, sitemap/index resources, robots,
// llms and redirect destinations, not just successfully extracted pages.
func (s *crawlSession) reserve(key string) error {
	if s.frontier == nil {
		s.frontier = make(map[string]bool)
	}
	if s.frontier[key] {
		return nil
	}
	if len(s.frontier) >= s.cfg.MaxFrontier {
		return fmt.Errorf("%w: frontier limit %d", ErrIncomplete, s.cfg.MaxFrontier)
	}
	s.frontier[key] = true
	return nil
}
