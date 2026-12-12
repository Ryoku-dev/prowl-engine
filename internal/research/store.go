package research

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	_ "github.com/mattn/go-sqlite3"
	"github.com/neur0map/prowl/internal/boundedio"
	"github.com/neur0map/prowl/internal/brain"
	"github.com/neur0map/prowl/internal/learning"
	"github.com/neur0map/prowl/internal/netpolicy"
	"github.com/neur0map/prowl/internal/redact"
	"github.com/neur0map/prowl/internal/workspace"
)

// Store owns only research.db. It does not scan, index, or modify workspace files.
type Store struct {
	db        *sql.DB
	home      string
	owner     brain.Owner
	registry  brain.Registry
	retention Retention
	network   netpolicy.Policy
	now       func() time.Time
	mu        sync.Mutex
}

const schema = `
CREATE TABLE IF NOT EXISTS research_meta(version INTEGER NOT NULL);
INSERT INTO research_meta SELECT 1 WHERE NOT EXISTS(SELECT 1 FROM research_meta);
CREATE TABLE IF NOT EXISTS research_scopes(scope TEXT PRIMARY KEY,generation INTEGER NOT NULL,sealed INTEGER NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS research_records(id TEXT PRIMARY KEY,scope TEXT NOT NULL,policy INTEGER NOT NULL,source_key TEXT NOT NULL,raw BLOB NOT NULL,text TEXT NOT NULL,metadata BLOB NOT NULL,expires INTEGER NOT NULL,fetched INTEGER NOT NULL,checked INTEGER NOT NULL,bytes INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS research_scope ON research_records(scope,policy,expires);
CREATE INDEX IF NOT EXISTS research_source ON research_records(scope,source_key);
CREATE TABLE IF NOT EXISTS research_edges(scope TEXT NOT NULL,parent TEXT NOT NULL,child TEXT NOT NULL,PRIMARY KEY(scope,parent,child));
CREATE INDEX IF NOT EXISTS research_child ON research_edges(scope,child);
CREATE TABLE IF NOT EXISTS research_barriers(scope TEXT NOT NULL,key TEXT NOT NULL,PRIMARY KEY(scope,key));
CREATE TABLE IF NOT EXISTS research_lessons(scope TEXT NOT NULL,parent TEXT NOT NULL,ref TEXT NOT NULL,pending INTEGER NOT NULL DEFAULT 0,PRIMARY KEY(scope,parent,ref));
CREATE TABLE IF NOT EXISTS research_promotions(scope TEXT NOT NULL,parent TEXT NOT NULL,topic TEXT NOT NULL,pending INTEGER NOT NULL DEFAULT 0,PRIMARY KEY(scope,parent,topic));
CREATE TABLE IF NOT EXISTS research_purges(scope TEXT NOT NULL,operation TEXT NOT NULL,refs BLOB NOT NULL,PRIMARY KEY(scope,operation));
CREATE VIRTUAL TABLE IF NOT EXISTS research_fts USING fts5(id UNINDEXED,text,tokenize='unicode61');
INSERT INTO research_fts(research_fts,rank) VALUES('secure-delete',1);
`

// Open locates workspace identity only. It never starts an index, model, provider,
// or browser. Home defaults to the existing canonical workspace brain home.
func Open(ctx context.Context, opts Options) (*Store, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	owner := opts.Owner
	if opts.Start != "" {
		ws, err := workspace.LocateContext(ctx, opts.Start)
		if err != nil {
			return nil, err
		}
		located := brain.Owner{ProjectID: ws.ProjectID, WorktreeID: ws.WorktreeID}
		if owner != (brain.Owner{}) && owner != located {
			return nil, ErrConflict
		}
		owner = located
	}
	if !validOwner(owner) {
		return nil, ErrInvalid
	}
	home := opts.Home
	if home == "" {
		var err error
		home, err = workspace.BrainHome()
		if err != nil {
			return nil, err
		}
	}
	if !filepath.IsAbs(home) || filepath.Clean(home) == filepath.Dir(filepath.Clean(home)) {
		return nil, ErrInvalid
	}
	r := opts.Retention
	if r.TTL == 0 {
		r.TTL = 24 * time.Hour
	}
	if r.MaxBytes == 0 {
		r.MaxBytes = 32 << 20
	}
	if r.MaxRecords == 0 {
		r.MaxRecords = 512
	}
	if r.MaxRecordBytes == 0 {
		r.MaxRecordBytes = min(2<<20, r.MaxBytes)
	}
	if r.MaxBarriers == 0 {
		r.MaxBarriers = 16384
	}
	if r.TTL < 0 || r.TTL > 30*24*time.Hour || r.MaxBytes < 1024 || r.MaxBytes > 1<<30 || r.MaxRecords < 1 || r.MaxRecords > 100000 || r.MaxRecordBytes < 1 || r.MaxRecordBytes > r.MaxBytes || r.MaxBarriers < 1 || r.MaxBarriers > 1000000 {
		return nil, ErrInvalid
	}
	dir := filepath.Join(home, "research")
	root, err := privateRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	for _, suffix := range []string{"", "-journal", "-wal", "-shm"} {
		name := "research.db" + suffix
		info, e := root.Lstat(name)
		if errors.Is(e, os.ErrNotExist) {
			continue
		}
		if e != nil {
			return nil, e
		}
		if !info.Mode().IsRegular() {
			return nil, boundedio.ErrNonRegular
		}
		f, e := boundedio.OpenRegularNoFollow(root, name)
		if e != nil {
			return nil, e
		}
		e = f.Chmod(0600)
		f.Close()
		if e != nil {
			return nil, e
		}
	}
	f, err := root.OpenFile("research.db", os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	if err == nil {
		err = f.Close()
	} else if errors.Is(err, os.ErrExist) {
		err = nil
	}
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite3", sqliteDSN(filepath.Join(dir, "research.db"), runtime.GOOS == "windows"))
	if err != nil {
		return nil, err
	}
	fail := func(e error) (*Store, error) { db.Close(); return nil, e }
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	// DELETE journaling and secure_delete avoid uncheckpointed raw/FTS copies.
	if _, err = db.ExecContext(ctx, `PRAGMA journal_mode=DELETE; PRAGMA secure_delete=ON; PRAGMA temp_store=MEMORY;`); err != nil {
		return fail(err)
	}
	var version int
	err = db.QueryRowContext(ctx, `SELECT version FROM research_meta`).Scan(&version)
	if err == nil && version != 1 {
		return fail(ErrConflict)
	}
	// Schema errors other than a new database must not be treated as a reset.
	if err != nil && !strings.Contains(err.Error(), "no such table: research_meta") {
		return fail(err)
	}
	if _, err = db.ExecContext(ctx, schema); err != nil {
		return fail(err)
	}
	// Cap physical high-water storage as well as retained payload. FTS and replay
	// barriers require overhead, but their counts are independently bounded.
	pages := (r.MaxBytes*8+int64(r.MaxBarriers)*512+2<<20)/4096 + 1
	if _, err = db.ExecContext(ctx, fmt.Sprintf("PRAGMA max_page_count=%d", pages)); err != nil {
		return fail(err)
	}
	if opts.Registry == nil {
		registryPath := filepath.Join(home, "brain.db")
		info, e := os.Lstat(registryPath)
		if e != nil {
			return fail(e)
		}
		if !info.Mode().IsRegular() {
			return fail(boundedio.ErrNonRegular)
		}
		if _, err = db.ExecContext(ctx, `ATTACH DATABASE ? AS identity_registry`, registryPath); err != nil {
			return fail(err)
		}
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	return &Store{db: db, home: home, owner: owner, registry: opts.Registry, retention: r, network: opts.Network, now: now}, nil
}

func (s *Store) Close() error       { s.mu.Lock(); defer s.mu.Unlock(); return s.db.Close() }
func (s *Store) Owner() brain.Owner { return s.owner }

func validOwner(o brain.Owner) bool {
	_, err := brain.ParseRef((brain.Ref{Owner: o, ID: "research"}).String())
	return err == nil
}
func digest(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		fmt.Fprintf(h, "%d:", len(p))
		h.Write([]byte(p))
	}
	return hex.EncodeToString(h.Sum(nil))
}
func hashBytes(data []byte) string { h := sha256.Sum256(data); return hex.EncodeToString(h[:]) }
func scopeKey(a Access) string     { return digest(a.Owner.ProjectID, a.Owner.WorktreeID, a.SessionID) }
func idValid(id string) bool {
	if len(id) != 64 {
		return false
	}
	_, e := hex.DecodeString(id)
	return e == nil && strings.ToLower(id) == id
}

func (s *Store) gate(ctx context.Context, tx *sql.Tx, a Access, purge bool) (brain.Binding, error) {
	b, path, err := s.policyGate(ctx, tx, a, purge)
	if err != nil {
		return b, err
	}
	if !purge {
		config, e := learning.LoadConfigContext(ctx, path)
		if e != nil || !config.Enabled {
			return b, ErrPolicy
		}
	}
	return b, nil
}

func (s *Store) policyGate(ctx context.Context, tx *sql.Tx, a Access, purge bool) (brain.Binding, string, error) {
	if err := ctx.Err(); err != nil {
		return brain.Binding{}, "", err
	}
	if !validOwner(a.Owner) || a.Owner != s.owner || !validSession(a.SessionID) {
		return brain.Binding{}, "", ErrPolicy
	}
	session, present := brain.SessionFromContext(ctx)
	if a.SessionID != "" && (!present || session != a.SessionID) {
		return brain.Binding{}, "", ErrPolicy
	}
	if present && session != a.SessionID {
		return brain.Binding{}, "", ErrPolicy
	}
	var b brain.Binding
	var path string
	var err error
	if s.registry != nil {
		b, err = s.registry.LookupTx(ctx, tx, a.Owner)
		if err == nil && !filepath.IsAbs(b.SourceRoot) {
			return b, "", ErrPolicy
		}
		path = filepath.Join(b.SourceRoot, workspace.Dir, "learning.toml")
	} else {
		var ws *workspace.Workspace
		var p workspace.ProjectInfo
		ws, p, err = workspace.LookupTxContext(ctx, tx, a.Owner.ProjectID, a.Owner.WorktreeID)
		if err == nil {
			b = brain.Binding{Owner: a.Owner, SourceRoot: ws.Root, MemoryRoot: ws.Memory, Policy: p.Policy, PolicyVersion: uint64(p.PolicyRevision), Available: p.Available}
			path = filepath.Join(ws.Path, "learning.toml")
		}
	}
	if err != nil || b.Owner != a.Owner {
		return b, "", ErrPolicy
	}
	if !purge && (!b.Available || !b.Policy.MemoryEnabled || b.Policy.Sensitive || b.Policy.Excluded) {
		return b, "", ErrPolicy
	}
	return b, path, nil
}

func (s *Store) generation(ctx context.Context, tx *sql.Tx, scope string) (int64, error) {
	var g int64
	err := tx.QueryRowContext(ctx, `SELECT generation FROM research_scopes WHERE scope=?`, scope).Scan(&g)
	if !errors.Is(err, sql.ErrNoRows) {
		return g, err
	}
	var n int
	if err = tx.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM research_scopes)+(SELECT count(*) FROM research_barriers)`).Scan(&n); err != nil {
		return 0, err
	}
	if n >= s.retention.MaxBarriers {
		return 0, ErrCapacity
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO research_scopes(scope,generation) VALUES(?,0)`, scope)
	return 0, err
}

// Begin pins a live policy revision and clear generation, not a permission grant.
// Every subsequent operation repeats the live policy and session checks.
func (s *Store) Begin(ctx context.Context, a Access) (Ticket, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Ticket{}, err
	}
	defer tx.Rollback()
	b, err := s.gate(ctx, tx, a, false)
	if err != nil {
		return Ticket{}, err
	}
	scope := scopeKey(a)
	g, err := s.generation(ctx, tx, scope)
	if err != nil {
		return Ticket{}, err
	}
	var sealed int
	if err = tx.QueryRowContext(ctx, `SELECT sealed FROM research_scopes WHERE scope=?`, scope).Scan(&sealed); err != nil {
		return Ticket{}, err
	}
	if sealed != 0 {
		return Ticket{}, errors.Join(ErrBlocked, ErrCapacity)
	}
	if _, err = s.pruneScope(ctx, tx, a, b.PolicyVersion); err != nil {
		return Ticket{}, err
	}
	if err = tx.Commit(); err != nil {
		return Ticket{}, err
	}
	return Ticket{scope: scope, policy: b.PolicyVersion, generation: g, started: s.now().UTC()}, nil
}

func (s *Store) ticket(ctx context.Context, tx *sql.Tx, a Access, t Ticket) (brain.Binding, error) {
	b, err := s.gate(ctx, tx, a, false)
	if err != nil {
		return b, err
	}
	if t.scope != scopeKey(a) || t.started.IsZero() || t.policy != b.PolicyVersion {
		return b, ErrConflict
	}
	var g int64
	var sealed int
	if err = tx.QueryRowContext(ctx, `SELECT generation,sealed FROM research_scopes WHERE scope=?`, t.scope).Scan(&g, &sealed); err != nil {
		return b, ErrBlocked
	}
	if sealed != 0 {
		return b, errors.Join(ErrBlocked, ErrCapacity)
	}
	if g != t.generation {
		return b, ErrBlocked
	}
	if !s.now().Before(t.started.Add(s.retention.TTL)) {
		return b, ErrConflict
	}
	return b, nil
}

func safeText(v string) bool {
	if !utf8.ValidString(v) || strings.ContainsRune(v, 0) {
		return false
	}
	_, n := redact.Text(v)
	return n == 0 && !credentialPattern.MatchString(v)
}

func privateRoot(path string) (*os.Root, error) {
	clean := filepath.Clean(path)
	volume := filepath.VolumeName(clean) + string(filepath.Separator)
	root, err := os.OpenRoot(volume)
	if err != nil {
		return nil, err
	}
	for _, part := range strings.Split(strings.TrimPrefix(clean, volume), string(filepath.Separator)) {
		if part == "" {
			continue
		}
		info, e := root.Lstat(part)
		if errors.Is(e, os.ErrNotExist) {
			e = root.Mkdir(part, 0700)
			if e != nil && !errors.Is(e, os.ErrExist) {
				root.Close()
				return nil, e
			}
			info, e = root.Lstat(part)
		}
		if e != nil {
			root.Close()
			return nil, e
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			root.Close()
			return nil, boundedio.ErrSymlink
		}
		next, e := root.OpenRoot(part)
		root.Close()
		if e != nil {
			return nil, e
		}
		root = next
	}
	f, err := root.Open(".")
	if err != nil {
		root.Close()
		return nil, err
	}
	err = f.Chmod(0700)
	f.Close()
	if err != nil {
		root.Close()
		return nil, err
	}
	return root, nil
}

func sqliteDSN(path string, windows bool) string {
	if windows {
		path = strings.ReplaceAll(path, `\`, "/")
		if len(path) > 2 && path[1] == ':' {
			path = "/" + path
		}
	} else {
		path = filepath.ToSlash(path)
	}
	u := url.URL{Scheme: "file", Path: path}
	q := url.Values{"mode": {"rw"}, "_busy_timeout": {"1000"}, "_txlock": {"immediate"}, "_secure_delete": {"on"}}
	u.RawQuery = q.Encode()
	return u.String()
}

func (s *Store) load(ctx context.Context, tx *sql.Tx, a Access, id string, policy uint64) (Record, error) {
	var r Record
	var data []byte
	if !idValid(id) {
		return r, ErrInvalid
	}
	err := tx.QueryRowContext(ctx, `SELECT metadata FROM research_records WHERE id=? AND scope=? AND policy=? AND expires>?`, id, scopeKey(a), policy, s.now().UnixNano()).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return r, ErrNotFound
	}
	if err != nil {
		return r, err
	}
	if err = json.Unmarshal(data, &r); err != nil {
		return r, err
	}
	if r.ID != id || r.Ref != reference(a, id) || r.Version != Version || r.Trust != ExternalTrust {
		return Record{}, ErrConflict
	}
	var invalid int
	err = tx.QueryRowContext(ctx, `WITH RECURSIVE ancestors(id) AS (
 SELECT parent FROM research_edges WHERE scope=? AND child=?
 UNION SELECT e.parent FROM research_edges e JOIN ancestors a ON e.child=a.id WHERE e.scope=?
 ) SELECT count(*) FROM ancestors a LEFT JOIN research_records p ON p.id=a.id AND p.scope=? AND p.policy=? AND p.expires>? WHERE p.id IS NULL`, scopeKey(a), id, scopeKey(a), scopeKey(a), policy, s.now().UnixNano()).Scan(&invalid)
	if err != nil {
		return Record{}, err
	}
	if invalid != 0 {
		return Record{}, ErrNotFound
	}
	return r, nil
}

func (s *Store) Get(ctx context.Context, req GetRequest) (Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Record{}, err
	}
	defer tx.Rollback()
	b, err := s.gate(ctx, tx, req.Access, false)
	if err != nil {
		return Record{}, err
	}
	if _, err = s.pruneScope(ctx, tx, req.Access, b.PolicyVersion); err != nil {
		return Record{}, err
	}
	r, loadErr := s.load(ctx, tx, req.Access, req.ID, b.PolicyVersion)
	if loadErr != nil && !errors.Is(loadErr, ErrNotFound) {
		return Record{}, loadErr
	}
	if err = tx.Commit(); err != nil {
		return Record{}, err
	}
	return r, loadErr
}
