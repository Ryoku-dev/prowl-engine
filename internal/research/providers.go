package research

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"unicode"

	"github.com/neur0map/prowl/internal/netpolicy"
)

// Credential assignments are rejected, not redacted and transmitted. Queries
// are never built from a workspace, source file, conversation, or environment.
var credentialPattern = regexp.MustCompile(`(?i)(?:authorization["']?\s*[:=]\s*\S+|bearer\s+[a-z0-9._~+/=-]+|(?:api[_-]?key|access[_-]?token|refresh[_-]?token|password|passwd|secret|token|signature)["']?\s*[=:]\s*["']?[^\s"'<>]{3,}|-----BEGIN [A-Z ]*PRIVATE KEY-----)`)
var privateQueryPattern = regexp.MustCompile(`(?:^|\s)(?:[A-Za-z]:[\\/]|/[^/\s]|~[/\\]|\.{1,2}[/\\])|[\\]|(?:^|\s)(?:[A-Za-z0-9_.-]+/)+[A-Za-z0-9_.-]+|[{};]|(?i:\b(?:func|package|import)\s+\w+)`)

// ValidateProviderQuery enforces an explicitly supplied, single-line public
// search phrase. Host code must not manufacture Explicit=true for source text.
func ValidateProviderQuery(q ProviderQuery) error {
	if !q.Explicit || q.Limit < 0 || q.Limit > 50 || len(q.Query) == 0 || len(q.Query) > 2048 || strings.TrimSpace(q.Query) == "" {
		return ErrInvalid
	}
	if !safeText(q.Query) || privateQueryPattern.MatchString(q.Query) {
		return ErrSecret
	}
	if decoded, err := url.QueryUnescape(q.Query); err == nil && (!safeText(decoded) || privateQueryPattern.MatchString(decoded)) {
		return ErrSecret
	}
	for _, r := range q.Query {
		if unicode.IsControl(r) {
			return ErrSecret
		}
	}
	return nil
}

type BraveOptions struct {
	APIKey string
	// Endpoint defaults to Brave's documented primary Web Search API. A custom
	// endpoint is an explicit owner selection (for example an isolated fixture).
	Endpoint string
	Network  netpolicy.Policy
	MaxBytes int64
}

type SearXNGOptions struct {
	// Endpoint is the explicitly configured instance's /search endpoint.
	Endpoint string
	Network  netpolicy.Policy
	MaxBytes int64
}

type Brave struct {
	endpoint string
	key      string
	policy   netpolicy.Policy
	maxBytes int64
}
type SearXNG struct {
	endpoint string
	policy   netpolicy.Policy
	maxBytes int64
}

func providerEndpoint(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", ErrInvalid
	}
	canonical, err := netpolicy.CanonicalURL(u)
	if err != nil {
		return "", ErrInvalid
	}
	return canonical, nil
}
func providerBudget(n int64) (int64, error) {
	if n == 0 {
		n = 1 << 20
	}
	if n < 1 || n > 4<<20 {
		return 0, ErrInvalid
	}
	return n, nil
}

func NewBrave(opts BraveOptions) (*Brave, error) {
	if opts.APIKey == "" || len(opts.APIKey) > 4096 || !validHeader(opts.APIKey) {
		return nil, ErrInvalid
	}
	endpoint := opts.Endpoint
	if endpoint == "" {
		endpoint = "https://api.search.brave.com/res/v1/web/search"
	}
	canonical, err := providerEndpoint(endpoint)
	if err != nil {
		return nil, err
	}
	n, err := providerBudget(opts.MaxBytes)
	if err != nil {
		return nil, err
	}
	opts.Network.SameOrigin = true
	return &Brave{endpoint: canonical, key: opts.APIKey, policy: opts.Network, maxBytes: n}, nil
}
func NewSearXNG(opts SearXNGOptions) (*SearXNG, error) {
	if opts.Endpoint == "" {
		return nil, ErrInvalid
	}
	canonical, err := providerEndpoint(opts.Endpoint)
	if err != nil {
		return nil, err
	}
	n, err := providerBudget(opts.MaxBytes)
	if err != nil {
		return nil, err
	}
	opts.Network.SameOrigin = true
	return &SearXNG{endpoint: canonical, policy: opts.Network, maxBytes: n}, nil
}
func (b *Brave) Name() string   { return "brave" }
func (b *SearXNG) Name() string { return "searxng" }

func providerHTTP(ctx context.Context, endpoint string, params url.Values, key string, policy netpolicy.Policy, maxBytes int64) ([]byte, error) {
	u, err := url.Parse(endpoint)
	if err != nil {
		return nil, ErrInvalid
	}
	u.RawQuery = params.Encode()
	if err = netpolicy.ValidateURL(ctx, u, policy); err != nil {
		return nil, ErrProvider
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, ErrProvider
	}
	req.Header.Set("Accept", "application/json")
	if key != "" {
		req.Header.Set("X-Subscription-Token", key)
	}
	client := netpolicy.NewClient(policy)
	defer client.CloseIdleConnections()
	response, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, ErrProvider
	}
	defer response.Body.Close()
	// Never return provider response bodies, request URLs, or transport errors:
	// any of them may echo the query or an API credential.
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, fmt.Errorf("%w: HTTP %d", ErrProvider, response.StatusCode)
	}
	raw, err := netpolicy.ReadBody(response.Body, maxBytes)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, ErrProvider
	}
	return raw, nil
}

func (b *Brave) Search(ctx context.Context, q ProviderQuery) ([]ProviderResult, error) {
	if err := ValidateProviderQuery(q); err != nil {
		return nil, err
	}
	n := q.Limit
	if n == 0 {
		n = 10
	}
	if n > 20 {
		return nil, ErrInvalid
	}
	if strings.Contains(q.Query, b.key) {
		return nil, ErrSecret
	}
	raw, err := providerHTTP(ctx, b.endpoint, url.Values{"q": {q.Query}, "count": {fmt.Sprint(n)}}, b.key, b.policy, b.maxBytes)
	if err != nil {
		return nil, err
	}
	var envelope struct {
		Web *struct {
			Results []struct {
				URL         string `json:"url"`
				Title       string `json:"title"`
				Description string `json:"description"`
			} `json:"results"`
		} `json:"web"`
	}
	if err = json.Unmarshal(raw, &envelope); err != nil || envelope.Web == nil || envelope.Web.Results == nil {
		return nil, ErrProvider
	}
	out := make([]ProviderResult, 0, min(n, len(envelope.Web.Results)))
	for _, item := range envelope.Web.Results {
		if len(out) == n {
			break
		}
		if strings.Contains(item.URL, b.key) || strings.Contains(item.Title, b.key) || strings.Contains(item.Description, b.key) {
			return nil, ErrProvider
		}
		out = append(out, ProviderResult{URL: item.URL, Title: item.Title, Snippet: item.Description})
	}
	return validateResults(out)
}
func (b *SearXNG) Search(ctx context.Context, q ProviderQuery) ([]ProviderResult, error) {
	if err := ValidateProviderQuery(q); err != nil {
		return nil, err
	}
	n := q.Limit
	if n == 0 {
		n = 10
	}
	raw, err := providerHTTP(ctx, b.endpoint, url.Values{"q": {q.Query}, "format": {"json"}}, "", b.policy, b.maxBytes)
	if err != nil {
		return nil, err
	}
	var envelope struct {
		Results []struct {
			URL     string `json:"url"`
			Title   string `json:"title"`
			Content string `json:"content"`
		} `json:"results"`
	}
	if err = json.Unmarshal(raw, &envelope); err != nil || envelope.Results == nil {
		return nil, ErrProvider
	}
	out := make([]ProviderResult, 0, min(n, len(envelope.Results)))
	for _, item := range envelope.Results {
		if len(out) == n {
			break
		}
		out = append(out, ProviderResult{URL: item.URL, Title: item.Title, Snippet: item.Content})
	}
	return validateResults(out)
}
func validateResults(out []ProviderResult) ([]ProviderResult, error) {
	for _, r := range out {
		if !safeText(r.URL) || !safeText(r.Title) || !safeText(r.Snippet) || len(r.Title) > 4096 || len(r.Snippet) > 64<<10 {
			return nil, ErrProvider
		}
		if _, err := parsePublicIdentity(r.URL); err != nil {
			return nil, ErrProvider
		}
	}
	return out, nil
}
