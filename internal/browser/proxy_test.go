package browser

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/neur0map/prowl/internal/netpolicy"
)

func testProxy(t *testing.T, policy netpolicy.Policy, origin *url.URL, allow bool, maxBytes int64, requests int) (*guardedProxy, *networkBudget, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	budget := &networkBudget{maxBytes: maxBytes, maxRequests: requests, cancel: cancel}
	proxy, err := startProxy(ctx, policy, origin, allow, budget)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	t.Cleanup(func() { cancel(); proxy.close() })
	return proxy, budget, cancel
}

func proxyClient(t *testing.T, proxy *guardedProxy) *http.Client {
	t.Helper()
	u, err := url.Parse(proxy.address())
	if err != nil {
		t.Fatal(err)
	}
	transport := &http.Transport{Proxy: http.ProxyURL(u)}
	t.Cleanup(transport.CloseIdleConnections)
	return &http.Client{Transport: transport, Timeout: 2 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func TestProxyPrivateTargetsRequireExplicitPolicy(t *testing.T) {
	var reached atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached.Add(1)
		_, _ = io.WriteString(w, "local fixture")
	}))
	defer target.Close()
	for _, allow := range []bool{false, true} {
		t.Run(fmt.Sprint(allow), func(t *testing.T) {
			proxy, _, _ := testProxy(t, netpolicy.Policy{AllowPrivate: allow}, nil, false, 1<<20, 10)
			response, err := proxyClient(t, proxy).Get(target.URL)
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			if allow {
				body, err := io.ReadAll(response.Body)
				if err != nil || response.StatusCode != 200 || string(body) != "local fixture" {
					t.Fatalf("allowed request: status=%d body=%q error=%v", response.StatusCode, body, err)
				}
			} else if response.StatusCode != http.StatusForbidden {
				t.Fatalf("private target returned %d", response.StatusCode)
			}
		})
	}
	if reached.Load() != 1 {
		t.Fatalf("private endpoint received %d requests", reached.Load())
	}
}

func TestProxyValidatesCONNECTBeforeDial(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	proxy, _, _ := testProxy(t, netpolicy.Policy{}, nil, false, 1<<20, 10)
	conn, err := net.Dial("tcp", proxy.listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(time.Second))
	_, _ = fmt.Fprintf(conn, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", listener.Addr(), listener.Addr())
	response, err := http.ReadResponse(bufio.NewReader(conn), &http.Request{Method: http.MethodConnect})
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusForbidden {
		t.Fatalf("CONNECT to private endpoint returned %d", response.StatusCode)
	}
	if tcp, ok := listener.(*net.TCPListener); ok {
		_ = tcp.SetDeadline(time.Now())
		if c, err := tcp.Accept(); err == nil {
			c.Close()
			t.Fatal("denied CONNECT dialed private endpoint")
		}
	}
}

func TestProxyCONNECTCancellationClosesBothEnds(t *testing.T) {
	upstream, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer upstream.Close()
	peerDone := make(chan error, 1)
	go func() {
		c, err := upstream.Accept()
		if err != nil {
			peerDone <- err
			return
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(2 * time.Second))
		data := make([]byte, 4)
		if _, err = io.ReadFull(c, data); err != nil {
			peerDone <- err
			return
		}
		if string(data) != "ping" {
			peerDone <- fmt.Errorf("tunnel payload %q", data)
			return
		}
		if _, err = c.Write([]byte("pong")); err != nil {
			peerDone <- err
			return
		}
		var one [1]byte
		_, err = c.Read(one[:])
		peerDone <- err
	}()
	proxy, _, cancel := testProxy(t, netpolicy.Policy{AllowPrivate: true}, nil, true, 1<<20, 10)
	client, err := net.Dial("tcp", proxy.listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	_ = client.SetDeadline(time.Now().Add(2 * time.Second))
	// Include bytes in the CONNECT parser's buffer to exercise buffered data.
	_, _ = fmt.Fprintf(client, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\nping", upstream.Addr(), upstream.Addr())
	reader := bufio.NewReader(client)
	response, err := http.ReadResponse(reader, &http.Request{Method: http.MethodConnect})
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != 200 {
		t.Fatalf("CONNECT status %d", response.StatusCode)
	}
	payload := make([]byte, 4)
	if _, err = io.ReadFull(reader, payload); err != nil || string(payload) != "pong" {
		t.Fatalf("tunnel response %q: %v", payload, err)
	}
	cancel()
	var one [1]byte
	if _, err = reader.Read(one[:]); err == nil {
		t.Fatal("client tunnel remained open")
	} else if timeout, ok := err.(net.Error); ok && timeout.Timeout() {
		t.Fatal("client tunnel closed only at test timeout")
	}
	select {
	case err := <-peerDone:
		if err == nil {
			t.Fatal("upstream tunnel remained open")
		}
		if timeout, ok := err.(net.Error); ok && timeout.Timeout() {
			t.Fatal("upstream tunnel closed only at test timeout")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("upstream cancellation did not complete")
	}
}

func TestProxyDeniesPrivateRedirectHop(t *testing.T) {
	var reached atomic.Int32
	destination := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached.Add(1) }))
	defer destination.Close()
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, destination.URL, http.StatusFound) }))
	defer source.Close()
	origin, _ := url.Parse(source.URL)
	proxy, _, _ := testProxy(t, netpolicy.Policy{AllowPrivate: true, SameOrigin: true}, origin, false, 1<<20, 10)
	client := proxyClient(t, proxy)
	first, err := client.Get(source.URL)
	if err != nil {
		t.Fatal(err)
	}
	first.Body.Close()
	second, err := client.Get(first.Header.Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	second.Body.Close()
	if first.StatusCode != 302 || second.StatusCode != 403 || reached.Load() != 0 {
		t.Fatalf("redirect escape: source=%d destination=%d reached=%d", first.StatusCode, second.StatusCode, reached.Load())
	}
}

func TestProxyDeniesUnauthorizedMutationAndControlPorts(t *testing.T) {
	var reached atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { reached.Add(1); w.WriteHeader(204) }))
	defer target.Close()
	proxy, _, _ := testProxy(t, netpolicy.Policy{AllowPrivate: true}, nil, false, 1<<20, 10)
	client := proxyClient(t, proxy)
	response, err := client.Post(target.URL, "text/plain", strings.NewReader("change"))
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusForbidden || reached.Load() != 0 {
		t.Fatal("unauthorized POST reached the target")
	}
	u, _ := url.Parse(target.URL)
	_, port, _ := net.SplitHostPort(u.Host)
	var n int
	_, _ = fmt.Sscan(port, &n)
	proxy.denyPort(n)
	response, err = client.Get(target.URL)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusBadGateway || reached.Load() != 0 {
		t.Fatal("browser control port received page bytes")
	}
	response, err = client.Get(proxy.address())
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusBadGateway {
		t.Fatalf("proxy recursion returned %d", response.StatusCode)
	}
}

func TestProxyWireBudgetCancelsOversizedResponse(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, strings.Repeat("x", 8192)) }))
	defer target.Close()
	proxy, budget, _ := testProxy(t, netpolicy.Policy{AllowPrivate: true}, nil, false, 1024, 10)
	response, err := proxyClient(t, proxy).Get(target.URL)
	if err == nil {
		_, _ = io.Copy(io.Discard, response.Body)
		response.Body.Close()
	}
	if !errors.Is(budget.err(), ErrLimit) {
		t.Fatalf("oversized response failure = %v", budget.err())
	}
}

func TestCONNECTAuthorityRejectsAmbiguity(t *testing.T) {
	for _, authority := range []string{"localhost", "example.com:0", "example.com:65536", "example.com:abc", "user@example.com:443", "host/path:443", "host%00:443", "[::1]:-1", "host:443?x"} {
		if _, err := connectURL(authority); err == nil {
			t.Errorf("accepted %q", authority)
		}
	}
	u, err := connectURL("[2001:4860:4860::8888]:443")
	if err != nil || u.Hostname() != "2001:4860:4860::8888" {
		t.Fatalf("valid IPv6 CONNECT: %v %v", u, err)
	}
}

func TestProxyRequestBudgetStopsFurtherRequests(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "ok") }))
	defer target.Close()
	proxy, budget, _ := testProxy(t, netpolicy.Policy{AllowPrivate: true}, nil, false, 1<<20, 1)
	client := proxyClient(t, proxy)
	first, err := client.Get(target.URL)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, first.Body)
	first.Body.Close()
	second, err := client.Get(target.URL)
	if err == nil {
		second.Body.Close()
	}
	if !errors.Is(budget.err(), ErrLimit) {
		t.Fatalf("request ceiling failure: %v", budget.err())
	}
}

func TestProxyCloseJoinsInFlightUpstream(t *testing.T) {
	reached := make(chan struct{})
	canceled := make(chan struct{})
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(reached)
		<-r.Context().Done()
		close(canceled)
	}))
	defer target.Close()
	proxy, _, _ := testProxy(t, netpolicy.Policy{AllowPrivate: true}, nil, false, 1<<20, 10)
	client := proxyClient(t, proxy)
	finished := make(chan struct{})
	go func() {
		response, err := client.Get(target.URL)
		if err == nil {
			response.Body.Close()
		}
		close(finished)
	}()
	select {
	case <-reached:
	case <-time.After(time.Second):
		t.Fatal("upstream never started")
	}
	proxy.close()
	select {
	case <-canceled:
	case <-time.After(time.Second):
		t.Fatal("proxy close left upstream request running")
	}
	select {
	case <-finished:
	case <-time.After(time.Second):
		t.Fatal("proxy close left client operation running")
	}
	proxy.mu.Lock()
	remaining := len(proxy.conns)
	proxy.mu.Unlock()
	if remaining != 0 {
		t.Fatalf("proxy retained %d sockets after close", remaining)
	}
}
