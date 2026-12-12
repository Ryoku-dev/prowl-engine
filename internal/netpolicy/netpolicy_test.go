package netpolicy

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func parsedURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestForbiddenActualAddresses(t *testing.T) {
	for _, address := range []string{
		"0.0.0.0", "0.1.2.3", "10.0.0.1", "100.64.0.1", "100.100.100.200",
		"127.0.0.1", "169.254.169.254", "172.16.0.1", "192.0.0.9",
		"192.0.2.1", "192.88.99.1", "192.168.1.1", "198.18.0.1",
		"198.51.100.1", "203.0.113.1", "224.0.0.1", "240.0.0.1",
		"255.255.255.255", "168.63.129.16", "::", "::1", "::ffff:127.0.0.1",
		"::ffff:8.8.8.8", "64:ff9b::7f00:1", "100::1", "2001::1",
		"2001:2::1", "2001:db8::1", "2002:7f00:1::", "3fff::1", "4000::1",
		"fc00::1", "fd00:ec2::254", "fe80::1", "ff02::1",
	} {
		t.Run(address, func(t *testing.T) {
			_, err := DialContext(context.Background(), "tcp", net.JoinHostPort(address, "80"), Policy{})
			if !errors.Is(err, ErrForbiddenAddress) {
				t.Fatalf("address was not rejected before dial: %v", err)
			}
			var policyErr *Error
			if !errors.As(err, &policyErr) {
				t.Fatalf("missing typed policy error: %v", err)
			}
		})
	}
}

func TestExplicitPrivateAddressScope(t *testing.T) {
	for _, raw := range []string{"127.0.0.1", "10.0.0.1", "169.254.1.2", "::1", "fe80::1", "fd00::1", "::ffff:127.0.0.1"} {
		if !allowedAddress(netip.MustParseAddr(raw), Policy{AllowPrivate: true}) {
			t.Errorf("explicit local fixture address rejected: %s", raw)
		}
	}
	for _, raw := range []string{"0.0.0.0", "224.0.0.1", "192.0.2.1", "::", "ff02::1", "2001:db8::1"} {
		if allowedAddress(netip.MustParseAddr(raw), Policy{AllowPrivate: true}) {
			t.Errorf("private opt-in broadened to reserved address: %s", raw)
		}
	}
	for _, raw := range []string{"8.8.8.8", "1.1.1.1", "2001:4860:4860::8888", "2606:4700:4700::1111"} {
		if !allowedAddress(netip.MustParseAddr(raw), Policy{}) {
			t.Errorf("public address rejected: %s", raw)
		}
	}
}

func TestDialPinnedLocalAddressAndNetwork(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	conn, err := DialContext(context.Background(), "tcp4", listener.Addr().String(), Policy{AllowPrivate: true})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if conn.RemoteAddr().String() != listener.Addr().String() {
		t.Fatalf("unexpected peer: %s", conn.RemoteAddr())
	}
	accepted, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	accepted.Close()
	if _, err := DialContext(context.Background(), "udp", listener.Addr().String(), Policy{AllowPrivate: true}); !errors.Is(err, ErrUnsupportedNetwork) {
		t.Fatalf("non-TCP network accepted: %v", err)
	}
}

func TestPrivateRequestRequiresOptIn(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		io.WriteString(w, "fixture")
	}))
	defer server.Close()
	client := NewClient(Policy{})
	defer client.CloseIdleConnections()
	if response, err := client.Get(server.URL); !errors.Is(err, ErrForbiddenAddress) {
		if response != nil {
			response.Body.Close()
		}
		t.Fatalf("private request did not fail: %v", err)
	}
	if requests.Load() != 0 {
		t.Fatal("request reached forbidden address")
	}
	client = NewClient(Policy{AllowPrivate: true})
	defer client.CloseIdleConnections()
	response, err := client.Get(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, err := ReadBody(response.Body, 32)
	if err != nil || string(body) != "fixture" {
		t.Fatalf("fixture body %q: %v", body, err)
	}
}

func TestEveryRedirectRevalidated(t *testing.T) {
	var forbiddenRequests atomic.Int32
	destination := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		forbiddenRequests.Add(1)
	}))
	defer destination.Close()
	initial := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, destination.URL, http.StatusFound)
	}))
	defer initial.Close()
	for _, policy := range []Policy{
		{AllowPrivate: true, SameOrigin: true},
		{AllowPrivate: true, AllowedHosts: []string{parsedURL(t, initial.URL).Host}},
	} {
		client := NewClient(policy)
		response, err := client.Get(initial.URL)
		if response != nil {
			response.Body.Close()
		}
		client.CloseIdleConnections()
		if !errors.Is(err, ErrRedirect) && !errors.Is(err, ErrHostNotAllowed) {
			t.Fatalf("redirect policy bypass: %v", err)
		}
	}
	if forbiddenRequests.Load() != 0 {
		t.Fatal("redirect reached forbidden origin")
	}
}

func TestRedirectAddressAndSchemeChecks(t *testing.T) {
	client := NewClient(Policy{})
	via := []*http.Request{{URL: parsedURL(t, "https://8.8.8.8/start")}}
	for _, raw := range []string{"https://127.0.0.1/", "https://[::ffff:8.8.8.8]/", "https://[2001:db8::1]/", "http://8.8.8.8/", "file:///etc/passwd", "https://user:secret@8.8.8.8/"} {
		err := client.CheckRedirect(&http.Request{URL: parsedURL(t, raw)}, via)
		if err == nil {
			t.Errorf("redirect accepted: %s", raw)
		}
	}
	if err := client.CheckRedirect(&http.Request{URL: parsedURL(t, "https://1.1.1.1/")}, via); err != nil {
		t.Fatalf("safe public redirect: %v", err)
	}
}

func TestRedirectLimitCountsFollowedRedirects(t *testing.T) {
	client := NewClient(Policy{MaxRedirects: 1})
	request := &http.Request{URL: parsedURL(t, "https://8.8.8.8/")}
	if err := client.CheckRedirect(request, []*http.Request{request}); err != nil {
		t.Fatal(err)
	}
	if err := client.CheckRedirect(request, []*http.Request{request, request}); !errors.Is(err, ErrRedirect) {
		t.Fatalf("redirect limit ignored: %v", err)
	}
	client = NewClient(Policy{MaxRedirects: -1})
	if err := client.CheckRedirect(request, []*http.Request{request}); !errors.Is(err, ErrRedirect) {
		t.Fatalf("disabled redirect followed: %v", err)
	}
}

func TestNoEnvironmentProxyOrHostOverride(t *testing.T) {
	var proxyRequests atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyRequests.Add(1)
	}))
	defer proxy.Close()
	t.Setenv("HTTP_PROXY", proxy.URL)
	t.Setenv("HTTPS_PROXY", proxy.URL)
	t.Setenv("ALL_PROXY", proxy.URL)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "direct")
	}))
	defer server.Close()
	_, port, err := net.SplitHostPort(parsedURL(t, server.URL).Host)
	if err != nil {
		t.Fatal(err)
	}
	fixtureURL := "http://" + net.JoinHostPort("fixture.invalid", port)
	client := newClient(Policy{AllowPrivate: true}, func(ctx context.Context, network, host string) ([]netip.Addr, error) {
		if host != "fixture.invalid" {
			return nil, errors.New("unexpected fixture hostname")
		}
		return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
	})
	defer client.CloseIdleConnections()
	response, err := client.Get(fixtureURL)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if proxyRequests.Load() != 0 {
		t.Fatal("environment proxy used")
	}
	request, err := http.NewRequest(http.MethodGet, fixtureURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Host = "metadata.google.internal"
	if _, err := client.Do(request); !errors.Is(err, ErrInvalidURL) {
		t.Fatalf("Host override accepted: %v", err)
	}
}

func TestChunkedOversizeAndExactLimit(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "1234")
		w.(http.Flusher).Flush()
		io.WriteString(w, "5")
	}))
	defer server.Close()
	client := NewClient(Policy{AllowPrivate: true})
	defer client.CloseIdleConnections()
	response, err := client.Get(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.ContentLength != -1 {
		t.Fatalf("fixture is not chunked: %d", response.ContentLength)
	}
	body, err := ReadBody(response.Body, 4)
	if !errors.Is(err, ErrBodyTooLarge) || body != nil {
		t.Fatalf("oversize content escaped: %q %v", body, err)
	}
	body, err = ReadBody(strings.NewReader("1234"), 4)
	if err != nil || string(body) != "1234" {
		t.Fatalf("exact limit rejected: %q %v", body, err)
	}
	if _, err := ReadBody(strings.NewReader("x"), 0); !errors.Is(err, ErrBodyTooLarge) {
		t.Fatal(err)
	}
	if _, err := ReadBody(strings.NewReader(""), -1); !errors.Is(err, ErrInvalidLimit) {
		t.Fatal(err)
	}
}

func TestReadBodyOnlyConsumesLimitPlusOne(t *testing.T) {
	reader := strings.NewReader("123456789")
	if _, err := ReadBody(reader, 3); !errors.Is(err, ErrBodyTooLarge) {
		t.Fatal(err)
	}
	if reader.Len() != 5 {
		t.Fatalf("read past limit+1: remaining %d", reader.Len())
	}
}

func TestCancellationSurvivesDialAndValidation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := DialContext(ctx, "tcp", "127.0.0.1:80", Policy{AllowPrivate: true}); !errors.Is(err, context.Canceled) {
		t.Fatalf("dial cancellation: %v", err)
	}
	if err := ValidateURL(ctx, parsedURL(t, "https://example.invalid/"), Policy{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("validation cancellation: %v", err)
	}
}

func TestBodyReadCancellation(t *testing.T) {
	started := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		close(started)
		<-r.Context().Done()
	}))
	defer server.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	client := NewClient(Policy{AllowPrivate: true, Timeout: time.Second})
	defer client.CloseIdleConnections()
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	<-started
	cancel()
	if _, err := ReadBody(response.Body, 100); !errors.Is(err, context.Canceled) {
		t.Fatalf("body cancellation lost: %v", err)
	}
}

func TestCredentialsControlsAndAuthorityRejected(t *testing.T) {
	for _, raw := range []string{
		"https://user:secret@8.8.8.8/", "https://user@8.8.8.8/", "ftp://8.8.8.8/",
		"https://8.8.8.8:0/", "https://8.8.8.8:65536/", "https://8.8.8.8:/",
		"https://8.8.8.8/a%0db", "https://8.8.8.8/?x=%00", "https://[fe80::1%25eth0]/",
	} {
		u := parsedURL(t, raw)
		if err := ValidateURL(context.Background(), u, Policy{AllowPrivate: true}); !errors.Is(err, ErrInvalidURL) {
			t.Errorf("unsafe URL accepted: %s: %v", raw, err)
		}
		if _, err := CanonicalURL(u); !errors.Is(err, ErrInvalidURL) {
			t.Errorf("unsafe identity accepted: %s: %v", raw, err)
		}
	}
	_, err := CanonicalURL(&url.URL{Scheme: "https", Host: "8.8.8.8", Path: "/line\nbreak"})
	if !errors.Is(err, ErrInvalidURL) {
		t.Fatalf("decoded control accepted: %v", err)
	}
	if err := ValidateURL(context.Background(), parsedURL(t, "https://user:secret@8.8.8.8/"), Policy{}); strings.Contains(err.Error(), "secret") {
		t.Fatal("credentials leaked into error")
	}
}

func TestCanonicalURLPreservesMeaningfulDifferences(t *testing.T) {
	cases := map[string]string{
		"HTTPS://EXAMPLE.COM.:443/a#fragment":         "https://example.com/a",
		"http://EXAMPLE.COM:80/a/":                    "http://example.com/a/",
		"https://example.com:8443/a":                  "https://example.com:8443/a",
		"https://[2001:4860:4860:0:0:0:0:8888]:443/a": "https://[2001:4860:4860::8888]/a",
		"http://[::1]:8080/":                          "http://[::1]:8080/",
		"https://example.com/a%2Fb?q=b&a=1":           "https://example.com/a%2Fb?q=b&a=1",
		"https://example.com/a/../b?":                 "https://example.com/a/../b?",
	}
	for raw, want := range cases {
		u := parsedURL(t, raw)
		before := u.String()
		got, err := CanonicalURL(u)
		if err != nil || got != want {
			t.Errorf("%s: got %q, %v; want %q", raw, got, err, want)
		}
		if u.String() != before {
			t.Errorf("mutated input URL: %s", raw)
		}
	}
	for _, pair := range [][2]string{
		{"https://example.com/a", "https://example.com/a/"},
		{"https://example.com/a?x=1&y=2", "https://example.com/a?y=2&x=1"},
		{"https://example.com/a?x=1", "https://example.com/a?x=2"},
		{"https://example.com/a", "https://example.com/a?"},
		{"https://example.com/a%2Fb", "https://example.com/a/b"},
		{"https://example.com/a", "https://example.com:8443/a"},
	} {
		left, err := CanonicalURL(parsedURL(t, pair[0]))
		if err != nil {
			t.Fatal(err)
		}
		right, err := CanonicalURL(parsedURL(t, pair[1]))
		if err != nil {
			t.Fatal(err)
		}
		if left == right {
			t.Errorf("collapsed meaningful URL distinction: %v", pair)
		}
	}
}

func TestAllowlistMatchesExactHostAndOptionalPort(t *testing.T) {
	for _, test := range []struct {
		raw     string
		hosts   []string
		allowed bool
	}{
		{"https://8.8.8.8/", []string{"8.8.8.8"}, true},
		{"https://8.8.8.8/", []string{"8.8.8.8:443"}, true},
		{"https://8.8.8.8:8443/", []string{"8.8.8.8:443"}, false},
		{"https://8.8.8.8/", []string{"1.1.1.1"}, false},
		{"https://[2001:4860:4860::8888]/", []string{"[2001:4860:4860::8888]:443"}, true},
	} {
		err := ValidateURL(context.Background(), parsedURL(t, test.raw), Policy{AllowedHosts: test.hosts})
		if (err == nil) != test.allowed {
			t.Errorf("%s hosts=%v: %v", test.raw, test.hosts, err)
		}
	}
	if err := ValidateURL(context.Background(), parsedURL(t, "https://8.8.8.8/"), Policy{AllowedHosts: []string{"8.8.8.8", "*"}}); !errors.Is(err, ErrInvalidPolicy) {
		t.Fatalf("malformed policy ignored after matching entry: %v", err)
	}
}

func TestDialRejectsUnsafeDNSAnswersWithoutRedial(t *testing.T) {
	for _, answers := range [][]netip.Addr{
		{netip.MustParseAddr("127.0.0.1")},
		{netip.MustParseAddr("8.8.8.8"), netip.MustParseAddr("127.0.0.1")},
		{netip.MustParseAddr("::ffff:8.8.8.8")},
		{netip.MustParseAddr("2001:db8::1")},
	} {
		calls := 0
		lookup := func(ctx context.Context, network, host string) ([]netip.Addr, error) {
			calls++
			if host != "fixture.invalid" {
				t.Fatalf("unexpected DNS lookup: %s", host)
			}
			return answers, nil
		}
		conn, err := dialContext(context.Background(), "tcp", "fixture.invalid:80", Policy{}, lookup)
		if conn != nil {
			conn.Close()
			t.Fatal("unsafe DNS answer was dialed")
		}
		if !errors.Is(err, ErrForbiddenAddress) {
			t.Fatalf("unsafe DNS answers %v: %v", answers, err)
		}
		if calls != 1 {
			t.Fatalf("re-resolved hostname %d times", calls)
		}
	}
}

func TestDialPinsFirstResolutionToNumericPeer(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	_, port, err := net.SplitHostPort(listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	lookup := func(ctx context.Context, network, host string) ([]netip.Addr, error) {
		calls++
		if calls > 1 {
			return []netip.Addr{netip.MustParseAddr("192.0.2.1")}, nil
		}
		return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
	}
	conn, err := dialContext(context.Background(), "tcp4", net.JoinHostPort("fixture.invalid", port), Policy{AllowPrivate: true}, lookup)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if calls != 1 || conn.RemoteAddr().String() != listener.Addr().String() {
		t.Fatalf("dial did not pin resolution: calls=%d peer=%s", calls, conn.RemoteAddr())
	}
	accepted, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	accepted.Close()
}

func TestCancelDuringDNSLookup(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	started := make(chan struct{})
	result := make(chan error, 1)
	go func() {
		_, err := dialContext(ctx, "tcp", "fixture.invalid:80", Policy{}, func(ctx context.Context, network, host string) ([]netip.Addr, error) {
			close(started)
			<-ctx.Done()
			return nil, ctx.Err()
		})
		result <- err
	}()
	<-started
	cancel()
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Fatalf("DNS cancellation lost: %v", err)
	}
}

func TestCloudMetadataDeniedWithPrivateOptIn(t *testing.T) {
	for _, raw := range []string{
		"169.254.169.254", "169.254.170.2", "169.254.170.23", "169.254.0.23",
		"169.254.42.42", "100.100.100.200", "168.63.129.16", "192.0.0.192",
		"192.80.8.124", "fd00:ec2::254", "fd00:ec2::23", "fd20:ce::254",
		"fe80::a9fe:a9fe",
	} {
		addresses := []string{raw}
		if netip.MustParseAddr(raw).Is4() {
			addresses = append(addresses, "::ffff:"+raw)
		}
		for _, address := range addresses {
			for _, allowPrivate := range []bool{false, true} {
				policy := Policy{AllowPrivate: allowPrivate}
				u := &url.URL{Scheme: "http", Host: net.JoinHostPort(address, "80")}
				if err := ValidateURL(context.Background(), u, policy); !errors.Is(err, ErrForbiddenAddress) {
					t.Errorf("metadata validation %s private=%t: %v", address, allowPrivate, err)
				}
				conn, err := DialContext(context.Background(), "tcp", u.Host, policy)
				if conn != nil {
					conn.Close()
					t.Errorf("connected to metadata %s", address)
				}
				if !errors.Is(err, ErrForbiddenAddress) {
					t.Errorf("metadata dial %s private=%t: %v", address, allowPrivate, err)
				}
			}
		}
	}
}
