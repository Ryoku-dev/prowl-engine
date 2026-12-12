package workspace

import (
	"context"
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
	"strings"
	"time"

	"github.com/gofrs/flock"
	_ "github.com/mattn/go-sqlite3"
	"github.com/neur0map/prowl/internal/boundedio"
)

// Policy is explicitly persisted per repository. Defaults are private memory.
type Policy struct {
	MemoryEnabled bool   `json:"memory_enabled"`
	Sensitive     bool   `json:"sensitive"`
	ShareReusable bool   `json:"share_reusable"`
	Excluded      bool   `json:"excluded"`
	VaultPath     string `json:"vault_path,omitempty"`
}

type ProjectInfo struct {
	ProjectID      string `json:"project_id"`
	WorktreeID     string `json:"worktree_id"`
	Root           string `json:"root"`
	Name           string `json:"name"`
	Available      bool   `json:"available"`
	Policy         Policy `json:"policy"`
	PolicyRevision int64  `json:"policy_revision"`
}

// BrainHome discovers the private data location without creating anything.
func BrainHome() (string, error) {
	path := os.Getenv("PROWL_BRAIN_HOME")
	if path == "" {
		base := os.Getenv("XDG_DATA_HOME")
		if base == "" {
			home, err := os.UserHomeDir()
			if err != nil {
				return "", err
			}
			base = filepath.Join(home, ".local", "share")
		}
		path = filepath.Join(base, "prowl-agent", "brain")
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	// Resolve existing aliases without requiring the managed home to exist.
	base, suffix := absolute, ""
	for {
		resolved, err := filepath.EvalSymlinks(base)
		if err == nil {
			return filepath.Join(resolved, suffix), nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(base)
		if parent == base {
			return "", err
		}
		suffix = filepath.Join(filepath.Base(base), suffix)
		base = parent
	}
}

const catalogSchema = `
CREATE TABLE IF NOT EXISTS brain_workspace_meta (key TEXT PRIMARY KEY, value TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS brain_projects (
 project_id TEXT PRIMARY KEY, repo_key TEXT NOT NULL UNIQUE, name TEXT NOT NULL,
 policy_json TEXT NOT NULL, policy_revision INTEGER NOT NULL DEFAULT 1,
 created_at INTEGER NOT NULL, ai INTEGER NOT NULL DEFAULT 1);
CREATE TABLE IF NOT EXISTS brain_worktrees (
 worktree_id TEXT PRIMARY KEY, project_id TEXT NOT NULL REFERENCES brain_projects(project_id),
 root TEXT NOT NULL, root_key TEXT NOT NULL, admin_key TEXT NOT NULL,
 legacy_path TEXT NOT NULL DEFAULT '', legacy_db TEXT NOT NULL DEFAULT '',
 scopes_json TEXT NOT NULL DEFAULT '[]', registered INTEGER NOT NULL DEFAULT 1,
 roots_json TEXT NOT NULL DEFAULT '[]',
 memory_root TEXT NOT NULL,
 needs_revalidation INTEGER NOT NULL DEFAULT 0,
 UNIQUE(root_key, admin_key));
INSERT OR IGNORE INTO brain_workspace_meta(key,value) VALUES('schema_version','1');`

func sqliteDSN(path, mode string) string {
	return sqliteDSNForPath(path, mode, runtime.GOOS == "windows")
}

func sqliteDSNForPath(path, mode string, windows bool) string {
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
	q.Set("_foreign_keys", "on")
	return scheme + escapedPath + "?" + q.Encode()
}

// privateDirectory walks beneath a pinned filesystem root. Only the final
// managed directory is chmodded; preexisting user ancestors are untouched.
func privateDirectory(path string) error {
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	volume := filepath.VolumeName(abs) + string(filepath.Separator)
	root, err := os.OpenRoot(volume)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	for _, part := range strings.Split(strings.TrimPrefix(abs, volume), string(filepath.Separator)) {
		if part == "" {
			continue
		}
		info, err := root.Lstat(part)
		if errors.Is(err, os.ErrNotExist) {
			if err = root.Mkdir(part, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
				return err
			}
			info, err = root.Lstat(part)
		}
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return fmt.Errorf("%w: private directory %s", boundedio.ErrNotDirectory, path)
		}
		next, err := root.OpenRoot(part)
		if err != nil {
			return err
		}
		_ = root.Close()
		root = next
	}
	dir, err := root.Open(".")
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Chmod(0o700)
}

func checkRegular(path string) error {
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer root.Close()
	f, err := boundedio.OpenRegularNoFollow(root, filepath.Base(path))
	if err != nil {
		return err
	}
	return f.Close()
}

func lockContext(ctx context.Context, path string) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	defer root.Close()
	info, err := root.Lstat(filepath.Base(path))
	if err == nil && !info.Mode().IsRegular() {
		return nil, boundedio.ErrNonRegular
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	f, err := root.OpenFile(filepath.Base(path), os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err == nil {
		_ = f.Close()
	} else if !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	if err := checkRegular(path); err != nil {
		return nil, err
	}
	lock := flock.New(path)
	ok, err := lock.TryLockContext(ctx, 10*time.Millisecond)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errors.New("workspace lock not acquired")
	}
	return func() { _ = lock.Unlock() }, nil
}

func openCatalog(ctx context.Context, create bool) (*sql.DB, string, func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, "", nil, err
	}
	home, err := BrainHome()
	if err != nil {
		return nil, "", nil, err
	}
	if filepath.Dir(home) == home {
		return nil, home, nil, errors.New("brain home cannot be a filesystem root")
	}
	path := filepath.Join(home, "brain.db")
	if !create {
		if err := checkRegular(path); err != nil {
			return nil, home, nil, err
		}
	} else if err := privateDirectory(home); err != nil {
		return nil, home, nil, err
	}
	unlock := func() {}
	if create {
		unlock, err = lockContext(ctx, filepath.Join(home, "catalog.lock"))
		if err != nil {
			return nil, home, nil, err
		}
		if info, err := os.Lstat(path); err == nil {
			if !info.Mode().IsRegular() {
				unlock()
				return nil, home, nil, boundedio.ErrNonRegular
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			unlock()
			return nil, home, nil, err
		}
		file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
		if err == nil {
			_ = file.Close()
		} else if !errors.Is(err, os.ErrExist) {
			unlock()
			return nil, home, nil, err
		}
	}
	mode := "ro"
	if create {
		mode = "rwc"
	}
	db, err := sql.Open("sqlite3", sqliteDSN(path, mode))
	if err != nil {
		unlock()
		return nil, home, nil, err
	}
	db.SetMaxOpenConns(1)
	closeAll := func() { _ = db.Close(); unlock() }
	var version string
	err = db.QueryRowContext(ctx, `SELECT value FROM brain_workspace_meta WHERE key='schema_version'`).Scan(&version)
	if err == nil && version != "1" {
		closeAll()
		return nil, home, nil, fmt.Errorf("unsupported workspace catalog schema %q", version)
	}
	if err != nil {
		var exists int
		if e := db.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type='table' AND name='brain_workspace_meta'`).Scan(&exists); e != nil {
			closeAll()
			return nil, home, nil, e
		}
		if exists != 0 {
			closeAll()
			return nil, home, nil, err
		}
		if !create {
			closeAll()
			return nil, home, nil, os.ErrNotExist
		}
	}
	if create {
		if _, err := db.ExecContext(ctx, catalogSchema); err != nil {
			closeAll()
			return nil, home, nil, err
		}
		if err := os.Chmod(path, 0o600); err != nil {
			closeAll()
			return nil, home, nil, err
		}
		if err := importRegistry(ctx, db); err != nil {
			closeAll()
			return nil, home, nil, err
		}
	}
	return db, home, closeAll, nil
}

func opaqueID() (string, error) {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(id[:]), nil
}

func pathScope(root string) string {
	sum := sha256.Sum256([]byte(filepath.Clean(root)))
	return hex.EncodeToString(sum[:16])
}

func addScope(scopes []string, root string) []string {
	if root == "" {
		return scopes
	}
	scope := pathScope(root)
	for _, previous := range scopes {
		if previous == scope {
			return scopes
		}
	}
	return append(scopes, scope)
}

type catalogRecord struct {
	ProjectInfo
	repoKey, rootKey, adminKey, legacy, legacyDB string
	memoryRoot                                   string
	scopes                                       []string
	roots                                        []string
	created                                      int64
	ai                                           bool
}

const recordQuery = `SELECT p.project_id,w.worktree_id,w.root,p.name,p.policy_json,p.repo_key,w.root_key,w.admin_key,w.legacy_path,w.legacy_db,w.scopes_json,p.created_at,p.ai,p.policy_revision,w.roots_json,w.memory_root FROM brain_projects p JOIN brain_worktrees w ON w.project_id=p.project_id`

func scanRecord(row interface{ Scan(...any) error }) (catalogRecord, error) {
	var r catalogRecord
	var policy, scopes, roots string
	err := row.Scan(&r.ProjectID, &r.WorktreeID, &r.Root, &r.Name, &policy, &r.repoKey, &r.rootKey, &r.adminKey, &r.legacy, &r.legacyDB, &scopes, &r.created, &r.ai, &r.PolicyRevision, &roots, &r.memoryRoot)
	if err != nil {
		return r, err
	}
	for _, id := range []string{r.ProjectID, r.WorktreeID} {
		if len(id) != 32 {
			return r, ErrIdentityConflict
		}
		if _, err := hex.DecodeString(id); err != nil {
			return r, ErrIdentityConflict
		}
	}
	if err := json.Unmarshal([]byte(policy), &r.Policy); err != nil {
		return r, err
	}
	if err := json.Unmarshal([]byte(scopes), &r.scopes); err != nil {
		return r, err
	}
	if err := json.Unmarshal([]byte(roots), &r.roots); err != nil {
		return r, err
	}
	if !filepath.IsAbs(r.memoryRoot) || filepath.Clean(r.memoryRoot) != r.memoryRoot {
		return r, ErrIdentityConflict
	}
	r.Policy = normalizedPolicy(r.Policy)
	key, err := directoryIdentity(r.Root)
	r.Available = err == nil && key == r.rootKey
	if r.Available && r.repoKey != r.rootKey {
		common, admin, valid, _ := gitPaths(r.Root)
		commonKey, commonErr := directoryIdentity(common)
		adminKey, adminErr := directoryIdentity(admin)
		r.Available = valid && commonErr == nil && adminErr == nil && commonKey == r.repoKey && adminKey == r.adminKey
	}
	return r, nil
}

func managedWorkspace(home string, r catalogRecord) *Workspace {
	settings := filepath.Join(home, "projects", r.ProjectID, "settings")
	if r.legacy != "" {
		settings = r.legacy
	}
	derived := filepath.Join(home, "indexes", r.ProjectID, r.WorktreeID)
	w := atPaths(r.Root, settings, derived)
	if r.legacy == "" {
		w.Knowledge = filepath.Join(home, "projects", r.ProjectID, "knowledge")
		w.Proposals = filepath.Join(home, "projects", r.ProjectID, "proposals")
	}
	w.ProjectID, w.WorktreeID = r.ProjectID, r.WorktreeID
	w.LegacyPath, w.LegacyDB = r.legacy, r.legacyDB
	w.LegacyScopes = r.scopes
	w.LegacyRoots = r.roots
	w.Memory = r.memoryRoot
	return w
}

func prepareWorkspace(ctx context.Context, home string, r catalogRecord, d discovery) (*Workspace, error) {
	w := managedWorkspace(home, r)
	if err := revalidateDiscovery(d); err != nil {
		return nil, err
	}
	if err := preflightLegacy(ctx, w.LegacyDB); err != nil {
		return nil, err
	}
	if err := preflightLegacy(ctx, w.DB); err != nil {
		return nil, err
	}
	for _, path := range []string{w.Derived, w.Cache, w.Logs, filepath.Join(home, "projects", r.ProjectID, "settings")} {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := privateDirectory(path); err != nil {
			return nil, err
		}
	}
	if err := migrateLegacy(ctx, w); err != nil {
		return nil, err
	}
	if err := revalidateDiscovery(d); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return w, nil
}

func revalidateDiscovery(d discovery) error {
	key, err := directoryIdentity(d.root)
	if err != nil || key != d.rootKey {
		return errors.Join(boundedio.ErrChangedIdentity, err)
	}
	if d.repoKey != d.rootKey {
		common, admin, valid, _ := gitPaths(d.root)
		if !valid {
			return boundedio.ErrChangedIdentity
		}
		commonKey, err := directoryIdentity(common)
		if err != nil || commonKey != d.repoKey {
			return errors.Join(boundedio.ErrChangedIdentity, err)
		}
		adminKey, err := directoryIdentity(admin)
		if err != nil || adminKey != d.adminKey {
			return errors.Join(boundedio.ErrChangedIdentity, err)
		}
	}
	return nil
}

func finishWorkspace(ctx context.Context, db *sql.DB, home string, r catalogRecord, d discovery) (*Workspace, error) {
	w, err := prepareWorkspace(ctx, home, r, d)
	if err != nil {
		return nil, err
	}
	var dirty bool
	if err := db.QueryRowContext(ctx, `SELECT needs_revalidation FROM brain_worktrees WHERE worktree_id=?`, r.WorktreeID).Scan(&dirty); err != nil {
		return nil, err
	}
	if dirty {
		if err := invalidateDerived(ctx, w); err != nil {
			return nil, err
		}
		if _, err := db.ExecContext(ctx, `UPDATE brain_worktrees SET needs_revalidation=0 WHERE worktree_id=?`, r.WorktreeID); err != nil {
			return nil, err
		}
	}
	return w, nil
}

func claim(ctx context.Context, d discovery, explicit, derived bool) (*Workspace, error) {
	if derived {
		if err := preflightLegacy(ctx, d.legacyDB); err != nil {
			return nil, err
		}
	}
	db, home, closeAll, err := openCatalog(ctx, true)
	if err != nil {
		return nil, err
	}
	defer closeAll()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	r, err := scanRecord(tx.QueryRowContext(ctx, recordQuery+` WHERE w.root_key=? AND w.admin_key=?`, d.rootKey, d.adminKey))
	if errors.Is(err, sql.ErrNoRows) {
		// Registry imports retain missing roots without guessing a new identity.
		// Bind that reserved identity only when its exact location returns.
		reserved, reservedErr := scanRecord(tx.QueryRowContext(ctx, recordQuery+` WHERE w.root=? AND w.root_key LIKE 'unavailable:%'`, d.root))
		if reservedErr == nil {
			if reserved.Policy.Excluded && !explicit {
				return nil, ErrExcluded
			}
			if _, err = tx.ExecContext(ctx, `UPDATE brain_projects SET repo_key=? WHERE project_id=?`, d.repoKey, reserved.ProjectID); err == nil {
				_, err = tx.ExecContext(ctx, `UPDATE brain_worktrees SET root_key=?,admin_key=? WHERE worktree_id=?`, d.rootKey, d.adminKey, reserved.WorktreeID)
			}
			if err != nil {
				return nil, err
			}
			r = reserved
			r.repoKey, r.rootKey, r.adminKey = d.repoKey, d.rootKey, d.adminKey
			err = nil
		} else if !errors.Is(reservedErr, sql.ErrNoRows) {
			return nil, reservedErr
		}
	}
	if errors.Is(err, sql.ErrNoRows) {
		r = catalogRecord{ProjectInfo: ProjectInfo{Root: d.root, Name: filepath.Base(d.root), Policy: Policy{MemoryEnabled: true}}, repoKey: d.repoKey, rootKey: d.rootKey, adminKey: d.adminKey, created: time.Now().Unix(), ai: true}
		var policy string
		err = tx.QueryRowContext(ctx, `SELECT project_id,policy_json,name,created_at,ai FROM brain_projects WHERE repo_key=?`, d.repoKey).Scan(&r.ProjectID, &policy, &r.Name, &r.created, &r.ai)
		if errors.Is(err, sql.ErrNoRows) {
			r.ProjectID, err = opaqueID()
			if err != nil {
				return nil, err
			}
			encoded, _ := json.Marshal(r.Policy)
			_, err = tx.ExecContext(ctx, `INSERT INTO brain_projects(project_id,repo_key,name,policy_json,created_at,ai) VALUES(?,?,?,?,?,?)`, r.ProjectID, r.repoKey, r.Name, string(encoded), r.created, r.ai)
		} else if err == nil {
			err = json.Unmarshal([]byte(policy), &r.Policy)
		}
		if err != nil {
			return nil, err
		}
		if r.Policy.Excluded && !explicit {
			return nil, ErrExcluded
		}
		r.WorktreeID, err = opaqueID()
		if err != nil {
			return nil, err
		}
		r.memoryRoot = defaultMemoryRoot(home, r.ProjectID, r.WorktreeID)
		_, err = tx.ExecContext(ctx, `INSERT INTO brain_worktrees(worktree_id,project_id,root,root_key,admin_key,memory_root) VALUES(?,?,?,?,?,?)`, r.WorktreeID, r.ProjectID, d.root, d.rootKey, d.adminKey, r.memoryRoot)
	}
	if err != nil {
		return nil, err
	}
	if r.repoKey != d.repoKey {
		return nil, ErrIdentityConflict
	}
	if r.Policy.Excluded && !explicit {
		return nil, ErrExcluded
	}
	if err := revalidateDiscovery(d); err != nil {
		return nil, err
	}
	r.scopes = addScope(r.scopes, r.Root)
	r.scopes = addScope(r.scopes, d.root)
	r.roots = addRoot(addRoot(r.roots, r.Root), d.root)
	// Only an input naming the root itself is a root-scope alias; nested cwd
	// paths were never learning scopes.
	if canonical, err := canonicalDirectory(d.input); err == nil && canonical == d.root {
		r.scopes = addScope(r.scopes, d.input)
		r.roots = addRoot(r.roots, d.input)
	}
	r.Root, r.rootKey, r.adminKey, r.legacy, r.legacyDB = d.root, d.rootKey, d.adminKey, d.legacy, d.legacyDB
	encoded, _ := json.Marshal(r.scopes)
	roots, _ := json.Marshal(r.roots)
	_, err = tx.ExecContext(ctx, `UPDATE brain_worktrees SET needs_revalidation=CASE WHEN root<>? THEN 1 ELSE needs_revalidation END,root=?,legacy_path=?,legacy_db=?,scopes_json=?,roots_json=?,registered=1 WHERE worktree_id=?`, r.Root, r.Root, r.legacy, r.legacyDB, string(encoded), string(roots), r.WorktreeID)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	if !derived {
		return managedWorkspace(home, r), ctx.Err()
	}
	return finishWorkspace(ctx, db, home, r, d)
}

// LookupContext does not create state, scan for moved roots or forget missing ones.
func LookupContext(ctx context.Context, projectID, worktreeID string) (*Workspace, error) {
	db, home, closeAll, err := openCatalog(ctx, false)
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	defer closeAll()
	r, err := scanRecord(db.QueryRowContext(ctx, recordQuery+` WHERE p.project_id=? AND w.worktree_id=?`, projectID, worktreeID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return managedWorkspace(home, r), nil
}

// WorktreeInfoContext reads one registered owner and its current policy without
// enumerating other projects, initializing derived state, or scanning source.
func WorktreeInfoContext(ctx context.Context, projectID, worktreeID string) (ProjectInfo, error) {
	db, _, closeAll, err := openCatalog(ctx, false)
	if errors.Is(err, os.ErrNotExist) {
		return ProjectInfo{}, ErrNotFound
	}
	if err != nil {
		return ProjectInfo{}, err
	}
	defer closeAll()
	record, err := scanRecord(db.QueryRowContext(ctx, recordQuery+` WHERE p.project_id=? AND w.worktree_id=? AND w.registered=1`, projectID, worktreeID))
	if errors.Is(err, sql.ErrNoRows) {
		return ProjectInfo{}, ErrNotFound
	}
	if err != nil {
		return ProjectInfo{}, err
	}
	return record.ProjectInfo, nil
}

// EnsureDerivedContext prepares/migrates an already located identity. It does
// not discover or register unrelated projects.
func EnsureDerivedContext(ctx context.Context, projectID, worktreeID string) (*Workspace, error) {
	db, home, closeAll, err := openCatalog(ctx, true)
	if err != nil {
		return nil, err
	}
	defer closeAll()
	r, err := scanRecord(db.QueryRowContext(ctx, recordQuery+` WHERE p.project_id=? AND w.worktree_id=?`, projectID, worktreeID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if !r.Available {
		return nil, ErrNotFound
	}
	if r.Policy.Excluded {
		return nil, ErrExcluded
	}
	d, err := discover(ctx, r.Root, true)
	if err != nil {
		return nil, err
	}
	if d.rootKey != r.rootKey || d.repoKey != r.repoKey || d.adminKey != r.adminKey {
		return nil, ErrIdentityConflict
	}
	return finishWorkspace(ctx, db, home, r, d)
}

func ProjectsContext(ctx context.Context) ([]ProjectInfo, error) {
	db, _, closeAll, err := openCatalog(ctx, false)
	if errors.Is(err, os.ErrNotExist) {
		return legacyProjects(ctx)
	}
	if err != nil {
		return nil, err
	}
	defer closeAll()
	rows, err := db.QueryContext(ctx, recordQuery+` WHERE w.registered=1 ORDER BY w.root,w.worktree_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	projects := []ProjectInfo{}
	for rows.Next() {
		r, err := scanRecord(rows)
		if err != nil {
			return nil, err
		}
		projects = append(projects, r.ProjectInfo)
	}
	return projects, rows.Err()
}

func normalizedPolicy(policy Policy) Policy {
	if policy.Sensitive {
		policy.MemoryEnabled = false
		policy.ShareReusable = false
		policy.VaultPath = ""
	}
	return policy
}

func SetPolicyContext(ctx context.Context, projectID string, policy Policy) error {
	policy = normalizedPolicy(policy)
	if policy.VaultPath != "" {
		if !filepath.IsAbs(policy.VaultPath) {
			return errors.New("vault binding must be absolute")
		}
		canonical, err := canonicalDirectory(policy.VaultPath)
		if err != nil {
			return err
		}
		if canonical != filepath.Clean(policy.VaultPath) {
			return boundedio.ErrSymlink
		}
	}
	// Policy is an explicit action, but cannot create a missing catalog/project.
	home, err := BrainHome()
	if err != nil {
		return err
	}
	if err := checkRegular(filepath.Join(home, "brain.db")); err != nil {
		return err
	}
	db, _, closeAll, err := openCatalog(ctx, true)
	if err != nil {
		return err
	}
	defer closeAll()
	encoded, _ := json.Marshal(policy)
	result, err := db.ExecContext(ctx, `UPDATE brain_projects SET policy_json=?,policy_revision=policy_revision+1 WHERE project_id=?`, string(encoded), projectID)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n == 0 {
		return ErrNotFound
	}
	return err
}

// RelocateContext is the explicit cross-filesystem move seam. A live old root
// with a different directory identity is a copy, not a relocation.
func RelocateContext(ctx context.Context, projectID, worktreeID, newRoot string) (*Workspace, error) {
	d, err := discover(ctx, newRoot, true)
	if err != nil {
		return nil, err
	}
	db, home, closeAll, err := openCatalog(ctx, true)
	if err != nil {
		return nil, err
	}
	defer closeAll()
	r, err := scanRecord(db.QueryRowContext(ctx, recordQuery+` WHERE p.project_id=? AND w.worktree_id=?`, projectID, worktreeID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if r.rootKey != d.rootKey {
		// Git metadata availability is not directory liveness: removing or
		// replacing .git must not permit a live source to be treated as moved.
		oldRootKey, err := directoryIdentity(r.Root)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		if err == nil && (oldRootKey == r.rootKey || oldRootKey == d.rootKey) {
			// The original is still live, or the requested destination is a
			// replacement occupying its old path rather than the old identity.
			return nil, ErrIdentityConflict
		}
	}
	var conflicts int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM brain_worktrees WHERE worktree_id<>? AND (root_key=? OR (root=? AND registered=1))`, worktreeID, d.rootKey, d.root).Scan(&conflicts); err != nil {
		return nil, err
	}
	if conflicts != 0 {
		return nil, ErrIdentityConflict
	}
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM brain_projects WHERE project_id<>? AND repo_key=?`, projectID, d.repoKey).Scan(&conflicts); err != nil {
		return nil, err
	}
	if conflicts != 0 {
		return nil, ErrIdentityConflict
	}
	// Changing the common identity underneath other live worktrees is ambiguous.
	if r.repoKey != d.repoKey {
		if err := db.QueryRowContext(ctx, `SELECT count(*) FROM brain_worktrees WHERE project_id=? AND worktree_id<>?`, projectID, worktreeID).Scan(&conflicts); err != nil {
			return nil, err
		}
		if conflicts != 0 {
			return nil, ErrIdentityConflict
		}
	}
	r.scopes = addScope(addScope(r.scopes, r.Root), d.root)
	r.roots = addRoot(addRoot(r.roots, r.Root), d.root)
	r.Root, r.rootKey, r.adminKey, r.repoKey = d.root, d.rootKey, d.adminKey, d.repoKey
	r.legacy, r.legacyDB = d.legacy, d.legacyDB
	if err := rebindLegacyReceipt(ctx, managedWorkspace(home, r)); err != nil {
		return nil, err
	}
	w, err := prepareWorkspace(ctx, home, r, d)
	if err != nil {
		return nil, err
	}
	if err := invalidateDerived(ctx, w); err != nil {
		return nil, err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	encoded, _ := json.Marshal(r.scopes)
	if _, err := tx.ExecContext(ctx, `UPDATE brain_projects SET repo_key=? WHERE project_id=?`, d.repoKey, projectID); err != nil {
		return nil, err
	}
	roots, _ := json.Marshal(r.roots)
	if _, err := tx.ExecContext(ctx, `UPDATE brain_worktrees SET root=?,root_key=?,admin_key=?,legacy_path=?,legacy_db=?,scopes_json=?,roots_json=?,needs_revalidation=0,registered=1 WHERE worktree_id=?`, d.root, d.rootKey, d.adminKey, r.legacy, r.legacyDB, string(encoded), string(roots), worktreeID); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return w, nil
}

func attachedDiscovery(ctx context.Context, root, input string) (discovery, error) {
	var d discovery
	db, _, closeAll, err := openCatalog(ctx, false)
	if errors.Is(err, os.ErrNotExist) {
		return d, nil
	}
	if err != nil {
		return d, err
	}
	defer closeAll()
	key, err := directoryIdentity(root)
	if err != nil {
		return d, err
	}
	var encoded string
	err = db.QueryRowContext(ctx, `SELECT p.policy_json FROM brain_worktrees w JOIN brain_projects p ON p.project_id=w.project_id WHERE ((w.root_key=? AND w.admin_key=?) OR (w.root=? AND w.root_key LIKE 'unavailable:%')) AND w.registered=1`, key, key, root).Scan(&encoded)
	if errors.Is(err, sql.ErrNoRows) {
		return d, nil
	}
	if err != nil {
		return d, err
	}
	var policy Policy
	if err := json.Unmarshal([]byte(encoded), &policy); err != nil {
		return d, err
	}
	if policy.Excluded {
		return d, ErrExcluded
	}
	return discovered(root, input, "", "", "", "")
}

func sortedEntries(entries []Entry) []Entry {
	byRoot := make(map[string]Entry)
	for _, entry := range entries {
		if !filepath.IsAbs(entry.Root) {
			continue
		}
		entry.Root = filepath.Clean(entry.Root)
		if old, ok := byRoot[entry.Root]; !ok || entry.CreatedAt >= old.CreatedAt {
			byRoot[entry.Root] = entry
		}
	}
	out := make([]Entry, 0, len(byRoot))
	for _, entry := range byRoot {
		out = append(out, entry)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Root < out[j].Root })
	return out
}

// LookupTxContext reads binding and current privacy revision inside a caller's
// existing brain.db transaction. It never opens another connection, creates
// schema, claims identity, prepares directories or migrates an index.
func LookupTxContext(ctx context.Context, tx *sql.Tx, projectID, worktreeID string) (*Workspace, ProjectInfo, error) {
	home, err := BrainHome()
	if err != nil {
		return nil, ProjectInfo{}, err
	}
	r, err := scanRecord(tx.QueryRowContext(ctx, recordQuery+` WHERE p.project_id=? AND w.worktree_id=?`, projectID, worktreeID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ProjectInfo{}, ErrNotFound
	}
	if err != nil {
		return nil, ProjectInfo{}, err
	}
	return managedWorkspace(home, r), r.ProjectInfo, nil
}

func addRoot(roots []string, path string) []string {
	for _, root := range roots {
		if root == path {
			return roots
		}
	}
	return append(roots, path)
}

func defaultMemoryRoot(home, projectID, worktreeID string) string {
	return filepath.Join(home, "notes", "projects", projectID, "worktrees", worktreeID)
}

// SetMemoryRootContext publishes a verified notebook transfer, atomically and
// idempotently. It never transfers notes itself or changes sibling bindings.
// oldRoot may be absent after the notebook's recoverable transfer completed.
func SetMemoryRootContext(ctx context.Context, projectID, worktreeID, oldRoot, newRoot string) error {
	if !filepath.IsAbs(oldRoot) || filepath.Clean(oldRoot) != oldRoot || !filepath.IsAbs(newRoot) {
		return os.ErrInvalid
	}
	canonical, err := canonicalDirectory(newRoot)
	if err != nil {
		return err
	}
	if canonical != filepath.Clean(newRoot) {
		return boundedio.ErrSymlink
	}
	home, err := BrainHome()
	if err != nil {
		return err
	}
	if err := checkRegular(filepath.Join(home, "brain.db")); err != nil {
		return err
	}
	db, _, closeAll, err := openCatalog(ctx, true)
	if err != nil {
		return err
	}
	defer closeAll()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var current, encodedPolicy string
	err = tx.QueryRowContext(ctx, `SELECT w.memory_root,p.policy_json FROM brain_worktrees w JOIN brain_projects p ON p.project_id=w.project_id WHERE w.project_id=? AND w.worktree_id=?`, projectID, worktreeID).Scan(&current, &encodedPolicy)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if current == canonical {
		return nil
	}
	if current != oldRoot {
		return ErrIdentityConflict
	}
	var policy Policy
	if err := json.Unmarshal([]byte(encodedPolicy), &policy); err != nil {
		return err
	}
	policy = normalizedPolicy(policy)
	// Read privacy in the pointer's write transaction, not from an earlier
	// relocation preview. Revocation may not publish a new external binding;
	// returning to this worktree's exact private root removes that exposure.
	if canonical != defaultMemoryRoot(home, projectID, worktreeID) &&
		(!policy.MemoryEnabled || policy.Sensitive || policy.Excluded) {
		return ErrExcluded
	}
	result, err := tx.ExecContext(ctx, `UPDATE brain_worktrees SET memory_root=? WHERE project_id=? AND worktree_id=? AND memory_root=?`, canonical, projectID, worktreeID, oldRoot)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrIdentityConflict
	}
	if _, err := tx.ExecContext(ctx, `UPDATE brain_projects SET policy_revision=policy_revision+1 WHERE project_id=?`, projectID); err != nil {
		return err
	}
	return tx.Commit()
}
