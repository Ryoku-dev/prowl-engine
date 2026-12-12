package docs

import (
	"bytes"
	"compress/gzip"
	"encoding/xml"
	"fmt"
	"io"
	"net/url"
	"strings"

	"github.com/neur0map/prowl/internal/netpolicy"
)

func (s *crawlSession) sitemaps(roots []string, robots robotsRules, addPage func(string) error) error {
	queue := make([]string, 0, min(len(roots), s.cfg.MaxSitemaps))
	seen := make(map[string]bool)
	addMap := func(raw string) error {
		u, err := url.Parse(raw)
		if err != nil || !s.inScope(u) || robots.disallowed(u.EscapedPath()) {
			return nil
		}
		key, err := netpolicy.CanonicalURL(u)
		if err != nil || seen[key] {
			return nil
		}
		if len(seen) >= s.cfg.MaxSitemaps {
			return fmt.Errorf("%w: sitemap limit %d", ErrIncomplete, s.cfg.MaxSitemaps)
		}
		if err := s.reserve(key); err != nil {
			return err
		}
		seen[key] = true
		queue = append(queue, key)
		return nil
	}
	for _, root := range roots {
		if err := addMap(root); err != nil {
			return err
		}
	}
	locations := 0
	for head := 0; head < len(queue); head++ {
		if err := s.ctx.Err(); err != nil {
			return err
		}
		u, err := url.Parse(queue[head])
		if err != nil {
			return err
		}
		body, _, status, err := s.get(u, true)
		if err != nil {
			return err
		}
		if status != 200 {
			if queue[head] == s.optionalSitemap && (status == 404 || status == 410) {
				continue
			}
			return fmt.Errorf("sitemap %s: HTTP %d", u, status)
		}
		// HTTP Content-Encoding may already have been decompressed by the
		// guarded transport, regardless of a .gz suffix. Inspect the bytes.
		if bytes.HasPrefix(body, []byte{0x1f, 0x8b}) {
			reader, err := gzip.NewReader(bytes.NewReader(body))
			if err != nil {
				return fmt.Errorf("sitemap gzip: %w", err)
			}
			decoded, readErr := netpolicy.ReadBody(reader, min(int64(maxPageBytes), s.cfg.MaxBytes-s.bytes))
			closeErr := reader.Close()
			s.bytes += int64(len(decoded))
			if readErr != nil {
				return fmt.Errorf("sitemap decompression: %w", readErr)
			}
			if closeErr != nil {
				return closeErr
			}
			body = decoded
		}
		decoder := xml.NewDecoder(bytes.NewReader(body))
		var stack []string
		kind := ""
		closed := false
		for {
			if err := s.ctx.Err(); err != nil {
				return err
			}
			token, err := decoder.Token()
			if err == io.EOF {
				break
			}
			if err != nil {
				return fmt.Errorf("sitemap XML: %w", err)
			}
			switch token := token.(type) {
			case xml.StartElement:
				if len(stack) == 0 {
					if closed || (token.Name.Local != "urlset" && token.Name.Local != "sitemapindex") {
						return fmt.Errorf("unsupported sitemap root %q", token.Name.Local)
					}
					kind = token.Name.Local
				}
				if len(stack) >= 32 {
					return fmt.Errorf("%w: sitemap XML depth", ErrIncomplete)
				}
				if token.Name.Local == "loc" && len(stack) == 2 && ((kind == "urlset" && stack[1] == "url") || (kind == "sitemapindex" && stack[1] == "sitemap")) {
					var location string
					if err := decoder.DecodeElement(&location, &token); err != nil {
						return err
					}
					locations++
					if locations > s.cfg.MaxFrontier {
						return fmt.Errorf("%w: sitemap location limit", ErrIncomplete)
					}
					ref, err := url.Parse(strings.TrimSpace(location))
					if err != nil {
						return fmt.Errorf("invalid sitemap location: %w", err)
					}
					absolute := u.ResolveReference(ref)
					if !s.inScope(absolute) {
						continue
					}
					if kind == "sitemapindex" {
						err = addMap(absolute.String())
					} else {
						err = addPage(absolute.String())
					}
					if err != nil {
						return err
					}
					continue
				}
				stack = append(stack, token.Name.Local)
			case xml.EndElement:
				if len(stack) == 0 {
					return fmt.Errorf("invalid sitemap structure")
				}
				stack = stack[:len(stack)-1]
				if len(stack) == 0 {
					closed = true
				}
			}
		}
		if !closed {
			return fmt.Errorf("empty sitemap")
		}
	}
	return nil
}
