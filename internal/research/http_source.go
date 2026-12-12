package research

import (
	"context"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/neur0map/prowl/internal/docs"
	"github.com/neur0map/prowl/internal/netpolicy"
)

type fetchedDocument struct {
	raw                                                    []byte
	text, title, etag, lastModified, contentType, finalURL string
	notModified                                            bool
}

// fetchDocument is source/model-free and contains no cache or owner lookup.
// Its caller decides explicitly whether the result may be retained.
func fetchDocument(ctx context.Context, canonical string, policy netpolicy.Policy, maxBytes, maxTextBytes int64, cached Record) (fetchedDocument, error) {
	var out fetchedDocument
	u, err := url.Parse(canonical)
	if err != nil {
		return out, ErrInvalid
	}
	if err = netpolicy.ValidateURL(ctx, u, policy); err != nil {
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		return out, errors.New("research fetch destination denied")
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, canonical, nil)
	if err != nil {
		return out, ErrInvalid
	}
	request.Header.Set("Accept", "text/html, text/plain, text/markdown, application/json")
	if cached.ID != "" {
		if cached.ETag != "" {
			request.Header.Set("If-None-Match", cached.ETag)
		}
		if cached.LastModified != "" {
			request.Header.Set("If-Modified-Since", cached.LastModified)
		}
	}
	client := netpolicy.NewClient(policy)
	defer client.CloseIdleConnections()
	response, err := client.Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		return out, errors.New("research fetch request failed")
	}
	defer response.Body.Close()
	final, err := netpolicy.CanonicalURL(response.Request.URL)
	if err != nil {
		return out, ErrInvalid
	}
	if response.StatusCode == http.StatusNotModified {
		if cached.ID == "" || (cached.ETag == "" && cached.LastModified == "") {
			return out, errors.New("research fetch returned 304 without retained validators")
		}
		if final != cached.Provenance.FetchedURL {
			return out, ErrConflict
		}
		return fetchedDocument{notModified: true, finalURL: final}, nil
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return out, fmt.Errorf("research fetch HTTP status %d", response.StatusCode)
	}
	raw, err := netpolicy.ReadBody(response.Body, maxBytes)
	if err != nil {
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		return out, errors.New("research fetch response exceeds budget or is unreadable")
	}
	media, _, err := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if err != nil {
		return out, errors.New("research fetch requires an explicit supported text content type")
	}
	var text, title string
	switch media {
	case "text/html", "application/xhtml+xml":
		document, e := docs.ExtractHTML(raw, response.Request.URL)
		if e != nil {
			return out, errors.New("research HTML extraction failed")
		}
		text = document.Markdown
		title = document.Title
	case "text/plain", "text/markdown", "application/json":
		if !utf8.Valid(raw) {
			return out, errors.New("research fetch text is not UTF-8")
		}
		text = string(raw)
	default:
		return out, errors.New("research fetch content type is not supported text")
	}
	text = strings.ReplaceAll(text, "\r\n", "\n")
	if int64(len(text)) > maxTextBytes {
		return out, ErrBudget
	}
	if err = ctx.Err(); err != nil {
		return out, err
	}
	return fetchedDocument{raw: raw, text: text, title: title, etag: response.Header.Get("ETag"), lastModified: response.Header.Get("Last-Modified"), contentType: media, finalURL: final}, nil
}

func httpProvenance(requested, final string) Provenance {
	return Provenance{Producer: "prowl-http", Version: Version, Library: "prowl/internal/docs.ExtractHTML", LibraryVersion: "extract-html.v1", RequestedURL: requested, FetchedURL: final}
}
