package brain

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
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
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gofrs/flock"
	_ "github.com/mattn/go-sqlite3"
	"github.com/neur0map/prowl/internal/boundedio"
	"github.com/neur0map/prowl/internal/knowledge"
	"github.com/neur0map/prowl/internal/knowledge/okfv01"
	"github.com/neur0map/prowl/internal/redact"
	"github.com/neur0map/prowl/internal/workspace"
)

type Catalog struct {
	db         *sql.DB
	home       string
	registry   Registry
	retention  Retention
	foreground Budget
	now        func() time.Time
	key        []byte
}

const schema = `
CREATE TABLE IF NOT EXISTS brain_memory_meta(key TEXT PRIMARY KEY,value TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS brain_memory_records(ref TEXT PRIMARY KEY,project TEXT NOT NULL,worktree TEXT NOT NULL,topic TEXT NOT NULL,scope TEXT NOT NULL,session TEXT NOT NULL,kind TEXT NOT NULL,state TEXT NOT NULL,expires INTEGER NOT NULL DEFAULT 0,status TEXT NOT NULL DEFAULT '',freshness TEXT NOT NULL DEFAULT '',data BLOB NOT NULL,version INTEGER NOT NULL,UNIQUE(project,worktree,topic));
CREATE INDEX IF NOT EXISTS brain_memory_owner ON brain_memory_records(project,worktree,scope,session,state);
CREATE TABLE IF NOT EXISTS brain_memory_events(seq INTEGER PRIMARY KEY AUTOINCREMENT,key TEXT UNIQUE NOT NULL,project TEXT NOT NULL,worktree TEXT NOT NULL,topic TEXT NOT NULL,scope TEXT NOT NULL,session TEXT NOT NULL,accepted INTEGER NOT NULL,state TEXT NOT NULL,payload BLOB NOT NULL);
CREATE INDEX IF NOT EXISTS brain_memory_event_owner ON brain_memory_events(project,worktree,scope,session,accepted);
CREATE TABLE IF NOT EXISTS brain_memory_event_keys(key TEXT PRIMARY KEY,digest TEXT NOT NULL,state TEXT NOT NULL,refs BLOB NOT NULL,accepted INTEGER NOT NULL,result BLOB);
CREATE TABLE IF NOT EXISTS brain_memory_lineage(parent TEXT NOT NULL,child TEXT NOT NULL,event TEXT NOT NULL DEFAULT '',PRIMARY KEY(parent,child,event));
CREATE INDEX IF NOT EXISTS brain_memory_lineage_child ON brain_memory_lineage(child,parent);
CREATE TABLE IF NOT EXISTS brain_memory_event_outputs(event TEXT NOT NULL,ref TEXT NOT NULL,PRIMARY KEY(event,ref));
CREATE INDEX IF NOT EXISTS brain_memory_event_outputs_ref ON brain_memory_event_outputs(ref,event);
CREATE TABLE IF NOT EXISTS brain_memory_topics(topic TEXT PRIMARY KEY,ref TEXT UNIQUE NOT NULL);
CREATE TABLE IF NOT EXISTS brain_memory_notes_pending(ref TEXT PRIMARY KEY,project TEXT NOT NULL,worktree TEXT NOT NULL,event TEXT NOT NULL,policy INTEGER NOT NULL,data BLOB NOT NULL);
CREATE TABLE IF NOT EXISTS brain_memory_barriers(key TEXT PRIMARY KEY,generation INTEGER NOT NULL,admission TEXT NOT NULL DEFAULT '',permanent INTEGER NOT NULL DEFAULT 1);
CREATE TABLE IF NOT EXISTS brain_memory_operations(id TEXT PRIMARY KEY,data BLOB NOT NULL,state TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS brain_memory_vectors(ref TEXT NOT NULL,generation INTEGER NOT NULL,text_hash TEXT NOT NULL,model TEXT NOT NULL,dimension INTEGER NOT NULL,vector BLOB NOT NULL,PRIMARY KEY(ref,model,dimension));
CREATE TABLE IF NOT EXISTS brain_memory_models(model TEXT PRIMARY KEY,dimension INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS brain_memory_concepts(ref TEXT PRIMARY KEY,concept TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS brain_memory_concepts_key ON brain_memory_concepts(concept,ref);
CREATE TABLE IF NOT EXISTS brain_memory_search(ref TEXT PRIMARY KEY,hash TEXT NOT NULL,title TEXT NOT NULL,body TEXT NOT NULL);
CREATE VIRTUAL TABLE IF NOT EXISTS brain_memory_fts USING fts5(ref UNINDEXED,title,body);
CREATE TABLE IF NOT EXISTS brain_memory_legacy(ref TEXT NOT NULL,root TEXT NOT NULL,path TEXT NOT NULL,hash TEXT NOT NULL,db TEXT NOT NULL,id TEXT NOT NULL,root_identity TEXT NOT NULL,db_identity TEXT NOT NULL,PRIMARY KEY(ref,root,path,db));
CREATE TABLE IF NOT EXISTS brain_memory_imports(key TEXT PRIMARY KEY);
INSERT OR IGNORE INTO brain_memory_meta VALUES('schema_version','1');
`

func Open(ctx context.Context, opts Options) (*Catalog, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	home := opts.Home
	var err error
	if home == "" {
		home, err = workspace.BrainHome()
		if err != nil {
			return nil, err
		}
	}
	if !filepath.IsAbs(home) || filepath.Dir(home) == home {
		return nil, ErrInvalid
	}
	path := filepath.Join(home, "brain.db")
	// Read-only preflight is deliberately before chmod, mkdir, WAL or schema writes.
	if info, e := os.Lstat(path); e == nil {
		if !info.Mode().IsRegular() {
			return nil, boundedio.ErrNonRegular
		}
		probe, e := sql.Open("sqlite3", dsn(path, "ro"))
		if e != nil {
			return nil, e
		}
		_, e = memoryVersion(ctx, probe)
		probe.Close()
		if e != nil {
			return nil, e
		}
	} else if !errors.Is(e, os.ErrNotExist) || !opts.Create {
		return nil, e
	}
	if opts.Create {
		if err = privateDir(home); err != nil {
			return nil, err
		}
		f, e := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
		if e == nil {
			f.Close()
		} else if !errors.Is(e, os.ErrExist) {
			return nil, e
		}
	}
	if _, err = os.Stat(path); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite3", dsn(path, "rw"))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	c := &Catalog{db: db, home: home, registry: opts.Registry, retention: opts.Retention, foreground: opts.Foreground, now: opts.Now}
	var initTx *sql.Tx
	fail := func(e error) (*Catalog, error) {
		if initTx != nil {
			_ = initTx.Rollback()
		}
		db.Close()
		return nil, e
	}
	if c.registry == nil {
		c.registry = workspaceRegistry{}
	}
	if c.now == nil {
		c.now = time.Now
	}
	if c.retention.EventTTL == 0 {
		c.retention.EventTTL = 30 * 24 * time.Hour
	}
	if c.retention.MaxEventRows == 0 {
		c.retention.MaxEventRows = 10000
	}
	if c.retention.MaxEventBytes == 0 {
		c.retention.MaxEventBytes = 8 << 20
	}
	if c.retention.EventTTL < 0 || c.retention.MaxEventRows < 1 || c.retention.MaxEventBytes < 1 {
		return fail(ErrInvalid)
	}
	c.foreground, err = bounded(c.foreground, true)
	if err != nil {
		return fail(err)
	}
	initUnlock, e := c.policyGate(ctx)
	if e != nil {
		return fail(e)
	}
	defer initUnlock()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fail(err)
	}
	initTx = tx
	defer tx.Rollback()
	version, err := memoryVersion(ctx, tx)
	if err != nil {
		return fail(err)
	}
	if version == 0 && !opts.Create {
		return fail(os.ErrNotExist)
	}
	if _, err = tx.ExecContext(ctx, `PRAGMA secure_delete=ON;`); err != nil {
		return fail(err)
	}
	if _, err = tx.ExecContext(ctx, schema); err != nil {
		return fail(err)
	}
	// FTS5's secure-delete rejects older SQLite builds before private data enters.
	if _, err = tx.ExecContext(ctx, `INSERT INTO brain_memory_fts(brain_memory_fts,rank) VALUES('secure-delete',1)`); err != nil {
		return fail(fmt.Errorf("secure FTS deletion unavailable: %w", err))
	}
	var keyhex string
	err = tx.QueryRowContext(ctx, `SELECT value FROM brain_memory_meta WHERE key='hmac_key'`).Scan(&keyhex)
	if errors.Is(err, sql.ErrNoRows) {
		key := make([]byte, 32)
		if _, err = rand.Read(key); err != nil {
			return fail(err)
		}
		keyhex = hex.EncodeToString(key)
		_, err = tx.ExecContext(ctx, `INSERT INTO brain_memory_meta VALUES('hmac_key',?)`, keyhex)
	}
	if err != nil {
		return fail(err)
	}
	c.key, err = hex.DecodeString(keyhex)
	if err != nil || len(c.key) != 32 {
		return fail(errors.New("invalid private memory key"))
	}
	if err = tx.Commit(); err != nil {
		return fail(err)
	}
	if _, err = db.ExecContext(ctx, `PRAGMA journal_mode=WAL; PRAGMA secure_delete=ON;`); err != nil {
		return fail(err)
	}
	if err = c.privateFiles(); err != nil {
		return fail(err)
	}
	return c, nil
}

type queryRower interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func memoryVersion(ctx context.Context, q queryRower) (int, error) {
	var exists int
	if err := q.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE name='brain_memory_meta' AND type='table'`).Scan(&exists); err != nil {
		return 0, err
	}
	if exists == 0 {
		return 0, nil
	}
	var s string
	if err := q.QueryRowContext(ctx, `SELECT value FROM brain_memory_meta WHERE key='schema_version'`).Scan(&s); err != nil {
		return 0, err
	}
	v, err := strconv.Atoi(s)
	if err != nil || v != 1 {
		return 0, errors.New("unsupported brain memory schema")
	}
	return v, nil
}
func dsn(path, mode string) string {
	return dsnForPath(path, mode, runtime.GOOS == "windows")
}

func dsnForPath(path, mode string, windows bool) string {
	if windows {
		path = strings.ReplaceAll(path, `\`, "/")
		if len(path) >= 3 && path[1] == ':' && path[2] == '/' {
			path = "/" + path
		}
	} else {
		path = filepath.ToSlash(path)
	}
	escapedPath := (&url.URL{Path: path}).EscapedPath()
	scheme := "file:"
	if strings.HasPrefix(path, "/") {
		scheme = "file://"
	}
	q := url.Values{}
	q.Set("mode", mode)
	q.Set("_busy_timeout", "100")
	q.Set("_txlock", "immediate")
	q.Set("_secure_delete", "on")
	q.Set("_foreign_keys", "on")
	return scheme + escapedPath + "?" + q.Encode()
}
func privateDir(path string) error {
	if !filepath.IsAbs(path) {
		return ErrInvalid
	}
	clean := filepath.Clean(path)
	volume := filepath.VolumeName(clean) + string(filepath.Separator)
	root, err := os.OpenRoot(volume)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	for _, part := range strings.Split(strings.TrimPrefix(clean, volume), string(filepath.Separator)) {
		if part == "" {
			continue
		}
		i, e := root.Lstat(part)
		if errors.Is(e, os.ErrNotExist) {
			if e = root.Mkdir(part, 0700); e != nil && !errors.Is(e, os.ErrExist) {
				return e
			}
			i, e = root.Lstat(part)
		}
		if e != nil {
			return e
		}
		if !i.IsDir() || i.Mode()&os.ModeSymlink != 0 {
			return boundedio.ErrNonRegular
		}
		next, e := root.OpenRoot(part)
		if e != nil {
			return e
		}
		_ = root.Close()
		root = next
	}
	dir, err := root.Open(".")
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Chmod(0700)
}
func (c *Catalog) privateFiles() error {
	for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
		p := filepath.Join(c.home, "brain.db") + suffix
		i, e := os.Lstat(p)
		if errors.Is(e, os.ErrNotExist) {
			continue
		}
		if e != nil {
			return e
		}
		if !i.Mode().IsRegular() {
			return boundedio.ErrNonRegular
		}
		if e = os.Chmod(p, 0600); e != nil {
			return e
		}
	}
	return nil
}
func (c *Catalog) Close() error { return c.db.Close() }
func (c *Catalog) digest(parts ...string) string {
	h := hmac.New(sha256.New, c.key)
	for _, s := range parts {
		fmt.Fprintf(h, "%d:", len(s))
		h.Write([]byte(s))
	}
	return hex.EncodeToString(h.Sum(nil))
}
func hash(data []byte) string       { s := sha256.Sum256(data); return hex.EncodeToString(s[:]) }
func marshal(v any) ([]byte, error) { return json.Marshal(v) }
func (c *Catalog) gate(ctx context.Context, owners ...Owner) (func(), error) {
	owners = append([]Owner(nil), owners...)
	sort.Slice(owners, func(i, j int) bool { return ownerKey(owners[i]) < ownerKey(owners[j]) })
	var unlocks []func()
	release := func() {
		for i := len(unlocks) - 1; i >= 0; i-- {
			unlocks[i]()
		}
	}
	last := ""
	for _, o := range owners {
		if !validOwner(o) {
			release()
			return nil, ErrInvalid
		}
		key := ownerKey(o)
		if key == last {
			continue
		}
		last = key
		path := filepath.Join(c.home, "memory-"+c.digest("owner-lock", key)+".lock")
		if i, e := os.Lstat(path); e == nil && !i.Mode().IsRegular() {
			release()
			return nil, boundedio.ErrNonRegular
		}
		f := flock.New(path)
		ok, e := f.TryLockContext(ctx, 5*time.Millisecond)
		if e != nil || !ok {
			release()
			if e == nil {
				e = ctx.Err()
			}
			return nil, e
		}
		if e = os.Chmod(path, 0600); e != nil {
			f.Unlock()
			release()
			return nil, e
		}
		unlocks = append(unlocks, func() { _ = f.Unlock() })
	}
	return release, nil
}
func ownerKey(o Owner) string { return o.ProjectID + "/" + o.WorktreeID }
func allowed(b Binding) bool {
	return b.Policy.MemoryEnabled && !b.Policy.Sensitive && !b.Policy.Excluded
}
func bounded(b Budget, foreground bool) (Budget, error) {
	d := Budget{64, 32, 512 << 10, 200 * time.Millisecond}
	if foreground {
		d = Budget{8, 4, 64 << 10, 25 * time.Millisecond}
	}
	if b.MaxEvents == 0 {
		b.MaxEvents = d.MaxEvents
	}
	if b.MaxNotes == 0 {
		b.MaxNotes = d.MaxNotes
	}
	if b.MaxBytes == 0 {
		b.MaxBytes = d.MaxBytes
	}
	if b.MaxDuration == 0 {
		b.MaxDuration = d.MaxDuration
	}
	if b.MaxEvents < 1 || b.MaxEvents > 10000 || b.MaxNotes < 1 || b.MaxNotes > 2048 || b.MaxBytes < 1 || b.MaxBytes > 16<<20 || b.MaxDuration < 0 || b.MaxDuration > 5*time.Second {
		return b, ErrInvalid
	}
	return b, nil
}
func (c *Catalog) binding(ctx context.Context, o Owner) (Binding, error) {
	if !validOwner(o) {
		return Binding{}, ErrInvalid
	}
	tx, e := c.db.BeginTx(ctx, nil)
	if e != nil {
		return Binding{}, e
	}
	defer tx.Rollback()
	return c.registry.LookupTx(ctx, tx, o)
}
func readCanonical(ctx context.Context, b Binding, path string) (*knowledge.Document, []byte, error) {
	n, e := knowledge.OpenNotebook(ctx, b.MemoryRoot, okfv01.Codec{}, false)
	if e != nil {
		return nil, nil, e
	}
	defer n.Close()
	doc, data, e := n.ReadSnapshot(ctx, path)
	if e != nil {
		return nil, nil, e
	}
	if e = validateBytes(data); e != nil {
		return nil, nil, e
	}
	return doc, data, ctx.Err()
}
func validateBytes(data []byte) error {
	if _, n := redact.Text(string(data)); n > 0 {
		return errSecret
	}
	return nil
}

type workspaceRegistry struct{}

func (workspaceRegistry) LookupTx(ctx context.Context, tx *sql.Tx, o Owner) (Binding, error) {
	w, p, e := workspace.LookupTxContext(ctx, tx, o.ProjectID, o.WorktreeID)
	if e != nil {
		return Binding{}, e
	}
	return Binding{Owner: o, SourceRoot: w.Root, MemoryRoot: w.Memory, LegacyScopes: w.LegacyScopes, Policy: p.Policy, PolicyVersion: uint64(p.PolicyRevision), Available: p.Available}, nil
}
func normalizeSelection(s Selection, current Owner) (Selection, error) {
	if s.Mode == "" {
		s.Mode = SelectCurrent
	}
	switch s.Mode {
	case SelectCurrent:
		if !validOwner(current) {
			return s, ErrInvalid
		}
		if len(s.ProjectIDs) > 0 {
			return s, ErrInvalid
		}
	case SelectProjects:
		if len(s.ProjectIDs) == 0 || len(s.ProjectIDs) > 256 {
			return s, ErrInvalid
		}
	case SelectAll:
		if len(s.ProjectIDs) > 0 {
			return s, ErrInvalid
		}
	default:
		return s, ErrInvalid
	}
	for _, v := range append(append([]string(nil), s.ProjectIDs...), s.WorktreeIDs...) {
		if !identifier(v) {
			return s, ErrInvalid
		}
	}
	return s, nil
}
func (workspaceRegistry) SelectTx(ctx context.Context, tx *sql.Tx, current Owner, s Selection) ([]Binding, error) {
	s, e := normalizeSelection(s, current)
	if e != nil {
		return nil, e
	}
	query := `SELECT project_id,worktree_id FROM brain_worktrees WHERE 1=1`
	var args []any
	if s.Mode == SelectCurrent {
		query += ` AND project_id=? AND worktree_id=?`
		args = append(args, current.ProjectID, current.WorktreeID)
	} else if s.Mode == SelectProjects {
		query += ` AND project_id IN (` + placeholders(len(s.ProjectIDs)) + `)`
		for _, v := range s.ProjectIDs {
			args = append(args, v)
		}
	}
	if len(s.WorktreeIDs) > 0 {
		query += ` AND worktree_id IN (` + placeholders(len(s.WorktreeIDs)) + `)`
		for _, v := range s.WorktreeIDs {
			args = append(args, v)
		}
	}
	query += ` ORDER BY project_id,worktree_id`
	rows, e := tx.QueryContext(ctx, query, args...)
	if e != nil {
		return nil, e
	}
	var owners []Owner
	for rows.Next() {
		var o Owner
		if e = rows.Scan(&o.ProjectID, &o.WorktreeID); e != nil {
			rows.Close()
			return nil, e
		}
		owners = append(owners, o)
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return nil, e
	}
	out := make([]Binding, 0, len(owners))
	for _, o := range owners {
		b, e := (workspaceRegistry{}).LookupTx(ctx, tx, o)
		if e != nil {
			return nil, e
		}
		out = append(out, b)
	}
	return out, nil
}
func placeholders(n int) string { return strings.TrimSuffix(strings.Repeat("?,", n), ",") }
