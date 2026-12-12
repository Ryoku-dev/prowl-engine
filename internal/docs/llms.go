package docs

import (
	"crypto/sha256"
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

const minLLMSFullBytes = 2000

// This expression discovers Markdown links only. It is not a trust classifier.
var mdLinkRe = regexp.MustCompile(`\[[^\]]*\]\(([^)\s]+)(?:\s+[^)]*)?\)`)

func (s *crawlSession) llms(robots robotsRules) (*Document, []string, error) {
	fullURL := &url.URL{Scheme: s.cfg.Start.Scheme, Host: s.cfg.Start.Host, Path: "/llms-full.txt"}
	if !robots.disallowed(fullURL.EscapedPath()) && (!s.cfg.SamePathPrefix || underPrefix(fullURL.Path, strings.TrimSuffix(s.cfg.Start.Path, "/"))) {
		body, meta, status, err := s.get(fullURL, true)
		if err != nil {
			return nil, nil, err
		}
		if status == 200 && !strings.Contains(meta.ContentType, "text/html") && len(body) >= minLLMSFullBytes && !looksLikeInjection(string(body)) {
			md := strings.TrimSpace(string(body))
			return &Document{Title: s.cfg.Start.Host + " documentation", URL: fullURL.String(), Markdown: md, ContentHash: fmt.Sprintf("%x", sha256.Sum256([]byte(md))), Flags: []string{"external-untrusted"}}, nil, nil
		}
	}
	indexURL := &url.URL{Scheme: s.cfg.Start.Scheme, Host: s.cfg.Start.Host, Path: "/llms.txt"}
	if robots.disallowed(indexURL.EscapedPath()) {
		return nil, nil, nil
	}
	body, meta, status, err := s.get(indexURL, true)
	if err != nil {
		return nil, nil, err
	}
	if status != 200 || strings.Contains(meta.ContentType, "text/html") {
		return nil, nil, nil
	}
	var links []string
	seen := make(map[string]bool)
	matches := mdLinkRe.FindAllSubmatch(body, s.cfg.MaxFrontier+1)
	if len(matches) > s.cfg.MaxFrontier {
		return nil, nil, fmt.Errorf("%w: llms link discovery limit", ErrIncomplete)
	}
	for _, match := range matches {
		ref, err := url.Parse(strings.Trim(string(match[1]), "<>"))
		if err != nil {
			continue
		}
		u := indexURL.ResolveReference(ref)
		if !s.inScope(u) {
			continue
		}
		canonical := u.String()
		if seen[canonical] {
			continue
		}
		seen[canonical] = true
		if len(links) >= s.cfg.MaxFrontier {
			return nil, nil, fmt.Errorf("%w: llms frontier limit", ErrIncomplete)
		}
		links = append(links, canonical)
	}
	return nil, links, nil
}
