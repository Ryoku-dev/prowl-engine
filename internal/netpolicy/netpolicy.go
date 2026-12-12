// Package netpolicy provides HTTP-only, connection-time SSRF protection.
package netpolicy

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Policy restricts both initial requests and redirects. AllowedHosts contains
// exact hostnames or IP literals, optionally with a port (never URL patterns).
// An empty list permits any otherwise-safe host. SameOrigin restricts redirects
// to the initial scheme, host and effective port. HTTPS downgrades are always
// forbidden. MaxRedirects zero selects ten; a negative value forbids redirects.
// Timeout zero selects thirty seconds. AllowPrivate permits private, loopback,
// and link-local unicast addresses for explicit owner-controlled local testing;
// it never permits known cloud metadata/platform endpoints, unspecified,
// multicast, or reserved addresses.
type Policy struct {
	AllowPrivate bool
	AllowedHosts []string
	SameOrigin   bool
	MaxRedirects int
	Timeout      time.Duration
}

var (
	ErrInvalidURL         = errors.New("invalid HTTP URL")
	ErrInvalidPolicy      = errors.New("invalid network policy")
	ErrForbiddenAddress   = errors.New("network address is not permitted")
	ErrHostNotAllowed     = errors.New("host is not allowed")
	ErrRedirect           = errors.New("redirect is not permitted")
	ErrBodyTooLarge       = errors.New("response body exceeds byte limit")
	ErrInvalidLimit       = errors.New("body byte limit must not be negative")
	ErrUnsupportedNetwork = errors.New("only TCP connections are permitted")
)

// Error describes the failed operation without including URL credentials or
// query strings. Its underlying error supports errors.Is/errors.As, including
// cancellation, deadline and the policy sentinels above.
type Error struct {
	Op     string
	Target string
	Err    error
}

func (e *Error) Error() string {
	if e.Target == "" {
		return fmt.Sprintf("netpolicy %s: %v", e.Op, e.Err)
	}
	return fmt.Sprintf("netpolicy %s %q: %v", e.Op, e.Target, e.Err)
}

func (e *Error) Unwrap() error { return e.Err }

func (e *Error) Timeout() bool {
	var timeout interface{ Timeout() bool }
	return errors.As(e.Err, &timeout) && timeout.Timeout()
}

func failure(op, target string, err error) error {
	return &Error{Op: op, Target: target, Err: err}
}

const defaultTimeout = 30 * time.Second

func policyTimeout(p Policy) time.Duration {
	if p.Timeout > 0 {
		return p.Timeout
	}
	return defaultTimeout
}

// NewClient returns a client with no environment proxy, bounded lifetime, and
// policy checks on initial requests, every redirect, and every actual dial.
// The policy's host list is copied so later caller mutation cannot widen it.
func NewClient(p Policy) *http.Client {
	return newClient(p, net.DefaultResolver.LookupNetIP)
}

type lookupFunc func(context.Context, string, string) ([]netip.Addr, error)

func newClient(p Policy, lookup lookupFunc) *http.Client {
	p.AllowedHosts = append([]string(nil), p.AllowedHosts...)
	transport := &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			return dialContext(ctx, network, address, p, lookup)
		},
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          32,
		MaxIdleConnsPerHost:   4,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: policyTimeout(p),
		ExpectContinueTimeout: time.Second,
	}
	return &http.Client{
		Timeout:   policyTimeout(p),
		Transport: &guardedTransport{base: transport, policy: p},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			limit := p.MaxRedirects
			if limit == 0 {
				limit = 10
			}
			if limit < 0 || len(via) > limit {
				return failure("redirect", req.URL.Host, fmt.Errorf("%w: redirect limit", ErrRedirect))
			}
			if err := ValidateURL(req.Context(), req.URL, p); err != nil {
				return err
			}
			if len(via) == 0 {
				return nil
			}
			first, err := origin(via[0].URL)
			if err != nil {
				return err
			}
			next, err := origin(req.URL)
			if err != nil {
				return err
			}
			previous := strings.ToLower(via[len(via)-1].URL.Scheme)
			if previous == "https" && strings.ToLower(req.URL.Scheme) != "https" {
				return failure("redirect", req.URL.Host, fmt.Errorf("%w: HTTPS downgrade", ErrRedirect))
			}
			if p.SameOrigin && first != next {
				return failure("redirect", req.URL.Host, fmt.Errorf("%w: different origin", ErrRedirect))
			}
			return nil
		},
	}
}

type guardedTransport struct {
	base   *http.Transport
	policy Policy
}

func (t *guardedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if err := req.Context().Err(); err != nil {
		return nil, failure("request", "", err)
	}
	// DNS is checked by the dialer against the exact addresses it connects to,
	// rather than performing a second, racy hostname lookup before each request.
	if _, _, _, err := validateURL(req.URL, t.policy); err != nil {
		return nil, err
	}
	if req.Host != "" && !strings.EqualFold(req.Host, req.URL.Host) {
		return nil, failure("request", req.Host, fmt.Errorf("%w: overridden Host header", ErrInvalidURL))
	}
	return t.base.RoundTrip(req)
}

func (t *guardedTransport) CloseIdleConnections() { t.base.CloseIdleConnections() }

// ValidateURL checks syntax, the host allowlist, and every current DNS answer.
// Validation is not a reusable authorization: DialContext independently checks
// and pins the actual addresses used, preventing DNS rebinding between calls.
func ValidateURL(ctx context.Context, u *url.URL, p Policy) error {
	if err := ctx.Err(); err != nil {
		return failure("validate", "", err)
	}
	host, _, ip, err := validateURL(u, p)
	if err != nil {
		return err
	}
	if ip.IsValid() {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, policyTimeout(p))
	defer cancel()
	_, err = resolve(ctx, host, p)
	return err
}

func validateURL(u *url.URL, p Policy) (string, string, netip.Addr, error) {
	if p.Timeout < 0 {
		return "", "", netip.Addr{}, failure("validate", "", ErrInvalidPolicy)
	}
	scheme, host, port, ip, err := authority(u)
	if err != nil {
		return "", "", netip.Addr{}, err
	}
	if port == "" {
		port = defaultPort(scheme)
	}
	if err := allowHost(host, port, p); err != nil {
		return "", "", netip.Addr{}, err
	}
	if ip.IsValid() && !allowedAddress(ip, p) {
		return "", "", netip.Addr{}, failure("validate", host, ErrForbiddenAddress)
	}
	return host, port, ip, nil
}

func hasControl(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}

// authority validates syntax only. Identity normalization must not perform DNS
// or silently grant/revoke authorization for private fixture URLs.
func authority(u *url.URL) (scheme, host, port string, ip netip.Addr, err error) {
	bad := func(reason string) (string, string, string, netip.Addr, error) {
		return "", "", "", netip.Addr{}, failure("URL", "", fmt.Errorf("%w: %s", ErrInvalidURL, reason))
	}
	if u == nil {
		return bad("nil URL")
	}
	scheme = strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return bad("HTTP(S) scheme required")
	}
	if u.Opaque != "" || u.OmitHost || u.Host == "" {
		return bad("absolute hierarchical URL required")
	}
	if u.User != nil {
		return bad("embedded credentials")
	}
	serialized := u.String()
	decoded, decodeErr := url.PathUnescape(serialized)
	if decodeErr != nil {
		return bad("invalid percent escape")
	}
	if hasControl(serialized) || hasControl(decoded) {
		return bad("control character")
	}
	if strings.ContainsAny(u.Host, "\\/%?#@") {
		return bad("invalid authority")
	}
	if u.Path != "" && !strings.HasPrefix(u.Path, "/") {
		return bad("non-absolute path")
	}
	if u.RawPath != "" {
		path, pathErr := url.PathUnescape(u.RawPath)
		if pathErr != nil || path != u.Path {
			return bad("inconsistent escaped path")
		}
	}
	host = u.Hostname()
	port = u.Port()
	if strings.HasPrefix(u.Host, "[") {
		end := strings.IndexByte(u.Host, ']')
		if end < 0 {
			return bad("unclosed IPv6 literal")
		}
		suffix := u.Host[end+1:]
		if suffix != "" && (suffix[0] != ':' || port == "") {
			return bad("invalid port")
		}
		ip, err = netip.ParseAddr(host)
		if err != nil || !ip.Is6() || ip.Zone() != "" {
			return bad("invalid IPv6 literal")
		}
	} else {
		if strings.Count(u.Host, ":") > 1 {
			return bad("IPv6 literal requires brackets")
		}
		if strings.Contains(u.Host, ":") && port == "" {
			return bad("invalid port")
		}
		ip, _ = netip.ParseAddr(host)
	}
	if port != "" {
		n, portErr := strconv.ParseUint(port, 10, 16)
		if portErr != nil || n == 0 {
			return bad("invalid port")
		}
		port = strconv.FormatUint(n, 10)
	}
	if ip.IsValid() {
		host = ip.String()
	} else {
		host = strings.ToLower(strings.TrimSuffix(host, "."))
		if len(host) == 0 || len(host) > 253 {
			return bad("invalid hostname")
		}
		for _, label := range strings.Split(host, ".") {
			if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
				return bad("invalid hostname")
			}
			for _, c := range label {
				if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
					return bad("ASCII hostname required")
				}
			}
		}
	}
	return scheme, host, port, ip, nil
}

func defaultPort(scheme string) string {
	if scheme == "https" {
		return "443"
	}
	return "80"
}

func allowHost(host, port string, p Policy) error {
	if len(p.AllowedHosts) == 0 {
		return nil
	}
	matched := false
	for _, entry := range p.AllowedHosts {
		if strings.ContainsAny(entry, "/?#@") || hasControl(entry) {
			return failure("allowlist", "", ErrInvalidPolicy)
		}
		_, allowedHost, allowedPort, _, err := authority(&url.URL{Scheme: "http", Host: entry})
		if err != nil {
			return failure("allowlist", "", ErrInvalidPolicy)
		}
		if allowedHost == host && (allowedPort == "" || allowedPort == port) {
			matched = true
		}
	}
	if !matched {
		return failure("allowlist", host, ErrHostNotAllowed)
	}
	return nil
}

// DialContext resolves once, rejects mixed safe/unsafe answers, then connects
// directly to numeric IPs. No proxy, hostname redial, or alternate protocol can
// bypass the address check. The caller's deadline and policy timeout both apply.
func DialContext(ctx context.Context, network, address string, p Policy) (net.Conn, error) {
	return dialContext(ctx, network, address, p, net.DefaultResolver.LookupNetIP)
}

func dialContext(ctx context.Context, network, address string, p Policy, lookup lookupFunc) (net.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, failure("dial", address, err)
	}
	if network != "tcp" && network != "tcp4" && network != "tcp6" {
		return nil, failure("dial", address, ErrUnsupportedNetwork)
	}
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, failure("dial", address, fmt.Errorf("%w: host and port required", ErrInvalidURL))
	}
	// Reuse authority parsing for strict ports, literals, controls and allowlists.
	authorityHost := net.JoinHostPort(host, port)
	host, port, ip, err := validateURL(&url.URL{Scheme: "http", Host: authorityHost}, p)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, policyTimeout(p))
	defer cancel()
	var addresses []netip.Addr
	if ip.IsValid() {
		addresses = []netip.Addr{ip}
	} else {
		addresses, err = resolveWith(ctx, host, p, lookup)
		if err != nil {
			return nil, err
		}
	}
	var last error
	for _, candidate := range addresses {
		if network == "tcp4" && !candidate.Unmap().Is4() || network == "tcp6" && !candidate.Is6() {
			continue
		}
		if err := ctx.Err(); err != nil {
			return nil, failure("dial", address, err)
		}
		dialer := net.Dialer{KeepAlive: 30 * time.Second}
		conn, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(candidate.String(), port))
		if dialErr != nil {
			last = dialErr
			continue
		}
		remote, ok := conn.RemoteAddr().(*net.TCPAddr)
		if !ok {
			conn.Close()
			return nil, failure("dial", address, ErrForbiddenAddress)
		}
		actual, valid := netip.AddrFromSlice(remote.IP)
		if !valid || !allowedAddress(actual.Unmap(), p) || actual.Unmap() != candidate.Unmap() || remote.Port != mustPort(port) {
			conn.Close()
			return nil, failure("dial", address, ErrForbiddenAddress)
		}
		return conn, nil
	}
	if last == nil {
		last = fmt.Errorf("%w: no address for %s", ErrForbiddenAddress, network)
	}
	return nil, failure("dial", address, last)
}

func mustPort(port string) int { n, _ := strconv.Atoi(port); return n }

func resolve(ctx context.Context, host string, p Policy) ([]netip.Addr, error) {
	return resolveWith(ctx, host, p, net.DefaultResolver.LookupNetIP)
}

func resolveWith(ctx context.Context, host string, p Policy, lookup lookupFunc) ([]netip.Addr, error) {
	answers, err := lookup(ctx, "ip", host)
	if err != nil {
		return nil, failure("resolve", host, err)
	}
	if len(answers) == 0 {
		return nil, failure("resolve", host, fmt.Errorf("%w: no addresses", ErrForbiddenAddress))
	}
	for _, ip := range answers {
		if !allowedAddress(ip, p) {
			return nil, failure("resolve", host, ErrForbiddenAddress)
		}
	}
	return answers, nil
}

var reserved = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("168.63.129.16/32"), // Azure host platform/metadata endpoint.
	netip.MustParsePrefix("2001::/23"),        // IETF special-purpose space, including Teredo.
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"), // 6to4 embeds an otherwise unchecked IPv4 address.
	netip.MustParsePrefix("3fff::/20"),
}

var globalIPv6 = netip.MustParsePrefix("2000::/3")

// These are service addresses, not developer LAN/private destinations. Check
// them before the local-testing opt-in, including after unmapping IPv4-in-IPv6.
var cloudEndpoints = []netip.Addr{
	netip.MustParseAddr("169.254.169.254"), // Common IMDS endpoint.
	netip.MustParseAddr("169.254.170.2"),   // AWS ECS task credentials.
	netip.MustParseAddr("169.254.170.23"),  // AWS EKS pod identity.
	netip.MustParseAddr("169.254.0.23"),    // Tencent metadata.
	netip.MustParseAddr("169.254.42.42"),   // Scaleway metadata.
	netip.MustParseAddr("100.100.100.200"), // Alibaba metadata.
	netip.MustParseAddr("168.63.129.16"),   // Azure WireServer/platform endpoint.
	netip.MustParseAddr("192.0.0.192"),     // Oracle metadata.
	netip.MustParseAddr("192.80.8.124"),    // Equinix Metal metadata.
	netip.MustParseAddr("fd00:ec2::254"),   // AWS IPv6 IMDS.
	netip.MustParseAddr("fd00:ec2::23"),    // AWS IPv6 EKS pod identity.
	netip.MustParseAddr("fd20:ce::254"),    // Google IPv6 metadata.
	netip.MustParseAddr("fe80::a9fe:a9fe"), // OpenStack IPv6 metadata.
}

func allowedAddress(ip netip.Addr, p Policy) bool {
	if !ip.IsValid() || ip.Zone() != "" {
		return false
	}
	if ip.Is4In6() {
		if !p.AllowPrivate {
			return false
		}
		ip = ip.Unmap()
	}
	for _, endpoint := range cloudEndpoints {
		if ip == endpoint {
			return false
		}
	}
	if !ip.IsGlobalUnicast() {
		return p.AllowPrivate && (ip.IsLoopback() || ip.IsLinkLocalUnicast())
	}
	if ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
		return p.AllowPrivate
	}
	for _, prefix := range reserved {
		if prefix.Contains(ip) {
			return false
		}
	}
	if ip.Is6() && !globalIPv6.Contains(ip) {
		return false
	}
	return true
}

// ReadBody reads at most limit+1 bytes and returns no partial content if the
// limit is exceeded. Transport read errors, including cancellation, survive.
func ReadBody(reader io.Reader, limit int64) ([]byte, error) {
	if limit < 0 {
		return nil, failure("read body", "", ErrInvalidLimit)
	}
	readLimit := limit
	if readLimit < math.MaxInt64 {
		readLimit++
	}
	body, err := io.ReadAll(io.LimitReader(reader, readLimit))
	if err != nil {
		return nil, failure("read body", "", err)
	}
	if int64(len(body)) > limit {
		return nil, failure("read body", "", ErrBodyTooLarge)
	}
	return body, nil
}

// CanonicalURL returns a conservative identity, not an authorization. It strips
// fragments and normalizes scheme, host and default ports, but preserves path
// escaping, dot segments, query order, empty queries and trailing slashes.
func CanonicalURL(u *url.URL) (string, error) {
	scheme, host, port, _, err := authority(u)
	if err != nil {
		return "", err
	}
	copyURL := *u
	copyURL.Scheme = scheme
	copyURL.Host = host
	if strings.Contains(host, ":") {
		copyURL.Host = "[" + host + "]"
	}
	if port != "" && port != defaultPort(scheme) {
		copyURL.Host = net.JoinHostPort(host, port)
	}
	copyURL.Fragment = ""
	copyURL.RawFragment = ""
	return copyURL.String(), nil
}

func origin(u *url.URL) (string, error) {
	scheme, host, port, _, err := authority(u)
	if err != nil {
		return "", err
	}
	if port == "" {
		port = defaultPort(scheme)
	}
	return scheme + "://" + net.JoinHostPort(host, port), nil
}
