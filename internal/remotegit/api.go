// Package remotegit reads immutable Git snapshots without checking out or executing
// repository content. HTTPS is native Git protocol v2; SSH and local upload-pack
// subprocesses are available only when explicitly selected by the host.
package remotegit

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/neur0map/prowl/internal/evidence"
	"github.com/neur0map/prowl/internal/netpolicy"
	"github.com/neur0map/prowl/internal/remotegit/object"
)

type Transport string

const (
	HTTPS Transport = "https"
	SSH   Transport = "ssh"
	Local Transport = "local"
)

// AccessScope is a host-declared owner/session/auth-principal boundary, not a
// credential. Hosts must change it when permissions or the principal change.
// Authorization is sent only to the exact HTTPS origin, never to redirects.
type Config struct {
	URL           string
	Transport     Transport
	AccessScope   string
	Authorization string
	// ContinuationKey is an optional private 32-byte owner key. A nil key
	// restricts continuations to this client.
	ContinuationKey []byte
	CacheDir        string
	CacheBytes      int64
	Policy          netpolicy.Policy
	Limits          Limits
}

type Limits struct {
	MaxWireBytes         int64
	MaxDecompressedBytes int64
	MaxObjectBytes       int64
	MaxObjects           int
	MaxFiles             int
	MaxOutputBytes       int64
	MaxMatches           int
	MaxDepth             int
	MaxQueryBytes        int
	Timeout              time.Duration
}

func defaultLimits(l Limits) Limits {
	if l.MaxWireBytes <= 0 {
		l.MaxWireBytes = 32 << 20
	}
	if l.MaxDecompressedBytes <= 0 {
		l.MaxDecompressedBytes = 128 << 20
	}
	if l.MaxObjectBytes <= 0 {
		l.MaxObjectBytes = 16 << 20
	}
	if l.MaxObjects <= 0 {
		l.MaxObjects = 10000
	}
	if l.MaxFiles <= 0 {
		l.MaxFiles = 10000
	}
	if l.MaxOutputBytes <= 0 {
		l.MaxOutputBytes = 1 << 20
	}
	if l.MaxMatches <= 0 {
		l.MaxMatches = 100
	}
	if l.MaxDepth <= 0 {
		l.MaxDepth = 128
	}
	if l.MaxQueryBytes <= 0 {
		l.MaxQueryBytes = 4096
	}
	if l.Timeout <= 0 {
		l.Timeout = 30 * time.Second
	}
	return l
}

var (
	ErrLimit        = errors.New("remote git limit exceeded")
	ErrProtocol     = errors.New("invalid Git v2 response")
	ErrNotFound     = errors.New("remote git path or ref not found")
	ErrContinuation = errors.New("invalid or out-of-scope continuation")
	ErrUnsafePath   = errors.New("unsafe repository path")
	ErrClosed       = errors.New("remote git client closed")
)

type UnsupportedError struct {
	Feature string
	Value   string
}

func (e *UnsupportedError) Error() string {
	return fmt.Sprintf("remote git unsupported %s: %s", e.Feature, e.Value)
}

type LimitError struct{ Resource string }

func (e *LimitError) Error() string { return "remote git limit exceeded: " + e.Resource }
func (e *LimitError) Unwrap() error { return ErrLimit }

type Snapshot struct {
	Repository   string `json:"repository"`
	RequestedRef string `json:"requested_ref"`
	Commit       string `json:"commit"`
	RootTree     string `json:"root_tree"`
}
type Cost struct {
	WireBytes         int64 `json:"wire_bytes"`
	DecompressedBytes int64 `json:"decompressed_bytes"`
	Objects           int   `json:"objects"`
	Blobs             int   `json:"blobs"`
	BlobBytes         int64 `json:"blob_bytes"`
}
type Result struct {
	Snapshot Snapshot          `json:"snapshot"`
	Source   evidence.Source   `json:"source"`
	Coverage evidence.Coverage `json:"coverage"`
	Skipped  map[string]int    `json:"skipped,omitempty"`
	Cost     Cost              `json:"cost"`
}
type OpenRequest struct{ Ref string }
type OpenResult struct{ Result }
type Entry struct {
	Path   string          `json:"path"`
	OID    string          `json:"oid"`
	Mode   uint32          `json:"mode"`
	Kind   string          `json:"kind"`
	Source evidence.Source `json:"source"`
}
type ListRequest struct {
	Path      string
	Recursive bool
	Limit     int
	Next      string
}
type ListResult struct {
	Result
	Entries []Entry `json:"entries"`
}
type FindRequest struct {
	Path    string
	Pattern string
	Limit   int
	Next    string
}
type FindResult struct {
	Result
	Entries []Entry `json:"entries"`
}
type ReadBatchRequest struct {
	Paths []string
	Next  string
}
type Blob struct {
	Entry
	Data  []byte   `json:"data"`
	Bytes int64    `json:"bytes"`
	Flags []string `json:"flags,omitempty"`
}
type ReadBatchResult struct {
	Result
	Blobs []Blob `json:"blobs"`
}
type SearchRequest struct {
	Path       string
	Query      string
	Regex      bool
	IgnoreCase bool
	Limit      int
	Next       string
}
type Match struct {
	Path   string          `json:"path"`
	OID    string          `json:"oid"`
	Line   int             `json:"line"`
	Text   string          `json:"text"`
	Source evidence.Source `json:"source"`
}
type SearchResult struct {
	Result
	Matches []Match `json:"matches"`
}
type Ref struct {
	Name     string `json:"name"`
	OID      string `json:"oid"`
	Peeled   string `json:"peeled,omitempty"`
	Symbolic string `json:"symbolic,omitempty"`
}
type RefsRequest struct {
	Prefix string
	Limit  int
	Next   string
}
type RefsResult struct {
	Result
	Refs []Ref `json:"refs"`
}
type LogRequest struct {
	Limit int
	Next  string
}
type Commit struct {
	OID     string          `json:"oid"`
	Tree    string          `json:"tree"`
	Parents []string        `json:"parents"`
	Author  string          `json:"author"`
	Time    time.Time       `json:"time"`
	Message string          `json:"message"`
	Source  evidence.Source `json:"source"`
}
type LogResult struct {
	Result
	Commits []Commit `json:"commits"`
}

// Full must be explicit. Otherwise Paths must contain selected files/directories.
// Materialization creates a new private scratch directory, never an existing checkout.
type MaterializeRequest struct {
	Paths      []string
	Full       bool
	ScratchDir string
}
type MaterializeResult struct {
	Result
	Directory    string `json:"directory"`
	cleanupDir   string
	Available    int `json:"available"`
	Materialized int `json:"materialized"`
	// IndexCoverage describes the files available to a caller's semantic index;
	// materialization itself does not run an indexer or imply symbol completeness.
	IndexCoverage evidence.Coverage `json:"index_coverage"`
}

func (r *MaterializeResult) Cleanup() error {
	if r.cleanupDir == "" {
		return nil
	}
	err := os.RemoveAll(r.cleanupDir)
	if err == nil {
		r.Directory = ""
		r.cleanupDir = ""
	}
	return err
}

type Client struct {
	cfg       Config
	canonical string
	endpoint  *url.URL
	cache     *objectCache
	scope     string
	tokenKey  [32]byte
	http      *http.Client
}
type Repository struct {
	client   *Client
	snapshot Snapshot
	commit   object.OID
	tree     object.OID
}

func (r *Repository) Snapshot() Snapshot { return r.snapshot }

// New performs no network requests and does not start Git or SSH.
func New(cfg Config) (*Client, error) {
	if strings.TrimSpace(cfg.AccessScope) == "" {
		return nil, errors.New("remote git requires an explicit access scope")
	}
	if len(cfg.URL) > 4096 || len(cfg.AccessScope) > 4096 {
		return nil, &LimitError{Resource: "identity"}
	}
	if cfg.Transport == "" {
		cfg.Transport = HTTPS
	}
	if cfg.CacheBytes <= 0 {
		cfg.CacheBytes = 256 << 20
	}
	cfg.Limits = defaultLimits(cfg.Limits)
	if cfg.CacheDir == "" {
		home := os.Getenv("PROWL_BRAIN_HOME")
		if home == "" {
			base := os.Getenv("XDG_DATA_HOME")
			if base == "" {
				h, err := os.UserHomeDir()
				if err != nil {
					return nil, err
				}
				base = filepath.Join(h, ".local", "share")
			}
			home = filepath.Join(base, "prowl-agent", "brain")
		}
		cfg.CacheDir = filepath.Join(home, "cache", "remote-git")
	}
	c := &Client{cfg: cfg}
	c.cfg.ContinuationKey = nil
	if cfg.ContinuationKey != nil && len(cfg.ContinuationKey) != sha256.Size {
		return nil, errors.New("remote Git continuation key must be 32 bytes")
	}
	u, err := url.Parse(cfg.URL)
	if err != nil {
		return nil, errors.New("invalid remote repository URL")
	}
	if strings.ContainsAny(cfg.URL, "\x00\r\n") {
		return nil, ErrUnsafePath
	}
	switch cfg.Transport {
	case HTTPS:
		if u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return nil, errors.New("remote Git HTTPS requires a credential-free https repository URL without query or fragment")
		}
		canonical, err := netpolicy.CanonicalURL(u)
		if err != nil {
			return nil, err
		}
		c.canonical = strings.TrimSuffix(canonical, "/")
		c.endpoint, err = url.Parse(c.canonical)
		if err != nil {
			return nil, err
		}
		if cfg.Authorization != "" && strings.ContainsAny(cfg.Authorization, "\r\n\x00") {
			return nil, errors.New("invalid authorization header")
		}
		if len(cfg.Authorization) > 16384 {
			return nil, &LimitError{Resource: "authorization-header"}
		}
		policy := cfg.Policy
		policy.SameOrigin = true
		c.http = netpolicy.NewClient(policy)
		// Git redirects could change repository membership as well as leak credentials.
		c.http.CheckRedirect = func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }
	case Local:
		if cfg.Authorization != "" {
			return nil, errors.New("local transport does not use HTTP authorization")
		}
		p := cfg.URL
		if u.Scheme == "file" {
			if (u.Host != "" && u.Host != "localhost") || u.RawQuery != "" || u.Fragment != "" {
				return nil, ErrUnsafePath
			}
			p = u.Path
		} else if u.Scheme != "" {
			return nil, ErrUnsafePath
		}
		if !filepath.IsAbs(p) {
			return nil, errors.New("local fixtures require an absolute bare-repository path")
		}
		p, err = filepath.EvalSymlinks(p)
		if err != nil {
			return nil, err
		}
		c.canonical = (&url.URL{Scheme: "file", Path: p}).String()
		c.endpoint = &url.URL{Scheme: "file", Path: p}
	case SSH:
		if cfg.Authorization != "" {
			return nil, errors.New("SSH transport does not use HTTP authorization")
		}
		if u.Scheme != "ssh" || u.Hostname() == "" || u.RawQuery != "" || u.Fragment != "" {
			return nil, errors.New("explicit SSH requires ssh://[user@]host/path")
		}
		if u.User != nil {
			if _, ok := u.User.Password(); ok {
				return nil, errors.New("SSH URL passwords are forbidden")
			}
			if !safeSSHWord(u.User.Username()) {
				return nil, ErrUnsafePath
			}
		}
		if !safeSSHPath(u.Path) {
			return nil, ErrUnsafePath
		}
		c.canonical = u.String()
		c.endpoint = u
	default:
		return nil, &UnsupportedError{Feature: "transport", Value: string(cfg.Transport)}
	}
	digest := sha256.Sum256([]byte(c.canonical + "\x00" + string(cfg.Transport) + "\x00" + cfg.AccessScope + "\x00" + cfg.Authorization))
	c.scope = hex.EncodeToString(digest[:])
	if cfg.ContinuationKey == nil {
		if _, err := rand.Read(c.tokenKey[:]); err != nil {
			return nil, err
		}
	} else {
		mac := hmac.New(sha256.New, cfg.ContinuationKey)
		mac.Write([]byte("prowl/remote-git/continuation/v1\x00"))
		mac.Write(digest[:])
		mac.Sum(c.tokenKey[:0])
	}
	c.cache = &objectCache{dir: filepath.Join(cfg.CacheDir, c.scope), max: cfg.CacheBytes}
	return c, nil
}

func (c *Client) Close() error {
	if c.http != nil {
		c.http.CloseIdleConnections()
	}
	return c.cache.close()
}
func Open(ctx context.Context, cfg Config, request OpenRequest) (*Repository, OpenResult, error) {
	c, err := New(cfg)
	if err != nil {
		return nil, OpenResult{}, err
	}
	r, result, err := c.Open(ctx, request)
	if err != nil {
		_ = c.Close()
	}
	return r, result, err
}
func (r *Repository) Close() error { return r.client.Close() }

func (r *Repository) source(p, oid string) evidence.Source {
	uri := r.snapshot.Repository
	if p != "" {
		uri += "#" + url.PathEscape(p)
	}
	return evidence.Source{Kind: "git", URI: uri, Revision: oid, Path: p, Trust: "external"}
}
func (r *Repository) result(scope []string) Result {
	return Result{Snapshot: r.snapshot, Source: r.source("", r.snapshot.Commit), Coverage: evidence.Coverage{Complete: true, Scope: scope}, Skipped: map[string]int{}}
}
func partial(r *Result, reason string) {
	r.Coverage.Complete = false
	if r.Coverage.Reason == "" {
		r.Coverage.Reason = reason
	} else if !strings.Contains(";"+r.Coverage.Reason+";", ";"+reason+";") {
		r.Coverage.Reason += ";" + reason
	}
}
func skip(r *Result, reason string) {
	r.Coverage.Skipped++
	r.Skipped[reason]++
	partial(r, "skipped-content")
}
func resultError(r *Result, err error) {
	if err != nil {
		partial(r, "error")
		var limit *LimitError
		if errors.As(err, &limit) {
			r.Coverage.Reason = "limit-" + limit.Resource
		}
		if errors.Is(err, context.Canceled) {
			r.Coverage.Reason = "canceled"
		}
		if errors.Is(err, context.DeadlineExceeded) {
			r.Coverage.Reason = "deadline"
		}
	}
}

type operation struct {
	ctx    context.Context
	cancel context.CancelFunc
	limits Limits
	cost   Cost
	output int64
	loaded map[object.OID]bool
	trees  map[object.OID][]object.Entry
	files  int
}

func (c *Client) operation(ctx context.Context) *operation {
	ctx, cancel := context.WithTimeout(ctx, c.cfg.Limits.Timeout)
	return &operation{ctx: ctx, cancel: cancel, limits: c.cfg.Limits, loaded: map[object.OID]bool{}, trees: map[object.OID][]object.Entry{}, output: 2048}
}
func (o *operation) admit(n int64) error {
	if err := o.ctx.Err(); err != nil {
		return err
	}
	if n > o.limits.MaxOutputBytes-o.output {
		return &LimitError{Resource: "output"}
	}
	o.output += n
	return nil
}
func (o *operation) chargeObject(oid object.OID, n int) error {
	if o.loaded[oid] {
		return nil
	}
	if err := o.ctx.Err(); err != nil {
		return err
	}
	if o.cost.Objects >= o.limits.MaxObjects {
		return &LimitError{Resource: "objects"}
	}
	if int64(n) > o.limits.MaxObjectBytes {
		return &LimitError{Resource: "object-bytes"}
	}
	if int64(n) > o.limits.MaxDecompressedBytes-o.cost.DecompressedBytes {
		return &LimitError{Resource: "decompressed"}
	}
	o.loaded[oid] = true
	o.cost.Objects++
	o.cost.DecompressedBytes += int64(n)
	return nil
}
