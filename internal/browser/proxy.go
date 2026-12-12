package browser

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/neur0map/prowl/internal/netpolicy"
)

type networkBudget struct {
	bytes       atomic.Int64
	requests    atomic.Int64
	maxBytes    int64
	maxRequests int
	cancel      context.CancelFunc
	mu          sync.Mutex
	failure     error
}

func (b *networkBudget) fail(err error) {
	b.mu.Lock()
	if b.failure == nil {
		b.failure = err
	}
	b.mu.Unlock()
	b.cancel()
}
func (b *networkBudget) err() error { b.mu.Lock(); defer b.mu.Unlock(); return b.failure }
func (b *networkBudget) request() bool {
	if b.requests.Add(1) > int64(b.maxRequests) {
		b.fail(fmt.Errorf("%w: network requests", ErrLimit))
		return false
	}
	return true
}
func (b *networkBudget) account(n int) error {
	if b.bytes.Add(int64(n)) > b.maxBytes {
		err := fmt.Errorf("%w: network wire bytes", ErrLimit)
		b.fail(err)
		return err
	}
	return nil
}

type meteredConn struct {
	net.Conn
	budget *networkBudget
}

func (c *meteredConn) Read(p []byte) (int, error) {
	remaining := c.budget.maxBytes - c.budget.bytes.Load()
	if remaining < 0 {
		return 0, ErrLimit
	}
	if int64(len(p)) > remaining+1 {
		p = p[:remaining+1]
	}
	n, err := c.Conn.Read(p)
	if e := c.budget.account(n); e != nil {
		return 0, e
	}
	return n, err
}
func (c *meteredConn) Write(p []byte) (int, error) {
	if err := c.budget.account(len(p)); err != nil {
		return 0, err
	}
	return c.Conn.Write(p)
}

type guardedProxy struct {
	ctx          context.Context
	policy       netpolicy.Policy
	origin       *url.URL
	allowChanges bool
	budget       *networkBudget
	listener     net.Listener
	server       *http.Server
	transport    *http.Transport
	slots        chan struct{}
	mu           sync.Mutex
	conns        map[net.Conn]struct{}
	deniedPorts  map[int]bool
	closed       bool
	done         chan struct{}
	handlers     sync.WaitGroup
}

func startProxy(ctx context.Context, p netpolicy.Policy, origin *url.URL, allowChanges bool, budget *networkBudget) (*guardedProxy, error) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	g := &guardedProxy{ctx: ctx, policy: p, origin: origin, allowChanges: allowChanges, budget: budget, listener: listener, slots: make(chan struct{}, 32), conns: make(map[net.Conn]struct{}), done: make(chan struct{})}
	g.deniedPorts = map[int]bool{listener.Addr().(*net.TCPAddr).Port: true}
	g.transport = &http.Transport{Proxy: nil, DialContext: g.dial, DisableKeepAlives: true, DisableCompression: true, MaxResponseHeaderBytes: 64 << 10, ResponseHeaderTimeout: 15 * time.Second, TLSHandshakeTimeout: 10 * time.Second}
	g.server = &http.Server{Handler: g, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: time.Second, MaxHeaderBytes: 64 << 10, BaseContext: func(net.Listener) context.Context { return ctx }, ConnState: g.connState}
	go func() { defer close(g.done); _ = g.server.Serve(listener) }()
	return g, nil
}

func (g *guardedProxy) address() string { return "http://" + g.listener.Addr().String() }
func (g *guardedProxy) connState(c net.Conn, state http.ConnState) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if state == http.StateClosed {
		delete(g.conns, c)
	} else {
		if g.closed {
			_ = c.Close()
		} else {
			g.conns[c] = struct{}{}
		}
	}
}
func (g *guardedProxy) dial(ctx context.Context, network, address string) (net.Conn, error) {
	c, err := netpolicy.DialContext(ctx, network, address, g.policy)
	if err != nil {
		return nil, err
	}
	if remote, ok := c.RemoteAddr().(*net.TCPAddr); ok && remote.IP.IsLoopback() {
		g.mu.Lock()
		denied := g.deniedPorts[remote.Port]
		g.mu.Unlock()
		if denied {
			_ = c.Close()
			return nil, errors.New("browser control/proxy endpoint is not a page destination")
		}
	}
	return &meteredConn{Conn: c, budget: g.budget}, nil
}
func (g *guardedProxy) denyPort(port int) { g.mu.Lock(); g.deniedPorts[port] = true; g.mu.Unlock() }
func (g *guardedProxy) close() {
	g.mu.Lock()
	g.closed = true
	for c := range g.conns {
		_ = c.Close()
	}
	clear(g.conns)
	g.mu.Unlock()
	_ = g.server.Close()
	g.transport.CloseIdleConnections()
	<-g.done
	g.handlers.Wait()
}

func checkDestination(ctx context.Context, u, origin *url.URL, p netpolicy.Policy) error {
	if err := netpolicy.ValidateURL(ctx, u, p); err != nil {
		return err
	}
	if p.SameOrigin && origin != nil && (u.Scheme != origin.Scheme || !strings.EqualFold(u.Hostname(), origin.Hostname()) || effectivePort(u) != effectivePort(origin)) {
		return errors.New("cross-origin browser request denied")
	}
	return nil
}
func effectivePort(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	if u.Scheme == "https" {
		return "443"
	}
	return "80"
}

func stripHopHeaders(h http.Header) {
	for _, list := range h.Values("Connection") {
		for _, name := range strings.Split(list, ",") {
			h.Del(strings.TrimSpace(name))
		}
	}
	for _, name := range []string{"Connection", "Proxy-Connection", "Proxy-Authenticate", "Proxy-Authorization", "Keep-Alive", "TE", "Trailer", "Transfer-Encoding", "Upgrade"} {
		h.Del(name)
	}
}

func (g *guardedProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	if g.closed {
		g.mu.Unlock()
		http.Error(w, "browser proxy closed", http.StatusServiceUnavailable)
		return
	}
	g.handlers.Add(1)
	g.mu.Unlock()
	defer g.handlers.Done()
	if !g.budget.request() {
		http.Error(w, "browser network request budget exceeded", http.StatusTooManyRequests)
		return
	}
	select {
	case g.slots <- struct{}{}:
		defer func() { <-g.slots }()
	default:
		http.Error(w, "browser proxy concurrency limit", http.StatusTooManyRequests)
		return
	}
	if r.Method == http.MethodConnect {
		g.connect(w, r)
		return
	}
	if r.Header.Get("Upgrade") != "" {
		http.Error(w, "protocol upgrade unsupported", http.StatusForbidden)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead && !g.allowChanges {
		http.Error(w, "state-changing request not authorized", http.StatusForbidden)
		return
	}
	if r.URL == nil || !r.URL.IsAbs() || r.URL.Scheme != "http" {
		http.Error(w, "absolute HTTP proxy URL required", http.StatusBadRequest)
		return
	}
	if err := checkDestination(r.Context(), r.URL, g.origin, g.policy); err != nil {
		http.Error(w, "browser destination denied", http.StatusForbidden)
		return
	}
	out := r.Clone(r.Context())
	out.RequestURI = ""
	out.Host = out.URL.Host
	stripHopHeaders(out.Header)
	out.Body = http.MaxBytesReader(w, r.Body, g.budget.maxBytes)
	response, err := g.transport.RoundTrip(out)
	if err != nil {
		http.Error(w, "guarded browser upstream failed", http.StatusBadGateway)
		return
	}
	defer response.Body.Close()
	stripHopHeaders(response.Header)
	for key, values := range response.Header {
		for _, v := range values {
			w.Header().Add(key, v)
		}
	}
	w.WriteHeader(response.StatusCode)
	_, _ = io.Copy(w, response.Body)
}

func connectURL(authority string) (*url.URL, error) {
	host, port, err := net.SplitHostPort(authority)
	if err != nil || host == "" || strings.ContainsAny(host, "/\\@?#%\r\n\t ") {
		return nil, errors.New("invalid CONNECT authority")
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return nil, errors.New("invalid CONNECT port")
	}
	u := &url.URL{Scheme: "https", Host: net.JoinHostPort(host, port)}
	return u, nil
}

func (g *guardedProxy) connect(w http.ResponseWriter, r *http.Request) {
	u, err := connectURL(r.Host)
	if err != nil {
		http.Error(w, "invalid CONNECT destination", http.StatusBadRequest)
		return
	}
	if err = checkDestination(r.Context(), u, g.origin, g.policy); err != nil {
		http.Error(w, "browser destination denied", http.StatusForbidden)
		return
	}
	upstream, err := g.dial(r.Context(), "tcp", u.Host)
	if err != nil {
		http.Error(w, "guarded browser connection failed", http.StatusBadGateway)
		return
	}
	defer upstream.Close()
	hijacker, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "CONNECT unavailable", http.StatusNotImplemented)
		return
	}
	client, buffered, err := hijacker.Hijack()
	if err != nil {
		return
	}
	defer func() { _ = client.Close(); g.mu.Lock(); delete(g.conns, client); g.mu.Unlock() }()
	if deadline, ok := g.ctx.Deadline(); ok {
		_ = client.SetDeadline(deadline)
		_ = upstream.SetDeadline(deadline)
	}
	stop := context.AfterFunc(g.ctx, func() { _ = client.Close(); _ = upstream.Close() })
	defer stop()
	if _, err = buffered.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		return
	}
	if err = buffered.Flush(); err != nil {
		return
	}
	done := make(chan struct{})
	go func() { _, _ = io.Copy(upstream, buffered); _ = upstream.Close(); _ = client.Close(); close(done) }()
	_, _ = io.Copy(client, upstream)
	_ = upstream.Close()
	_ = client.Close()
	<-done
}
