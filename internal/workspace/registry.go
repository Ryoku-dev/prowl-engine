package workspace

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/neur0map/prowl/internal/boundedio"
)

// Entry preserves the legacy registry consumer API. Missing roots remain listed.
type Entry struct {
	Root      string `json:"root"`
	CreatedAt int64  `json:"created_at"`
	AI        bool   `json:"ai"`
}

func registryPath() (string, error) {
	base := os.Getenv("XDG_STATE_HOME")
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		base = filepath.Join(home, ".local", "state")
	}
	return filepath.Join(base, "prowl-agent", "registry.json"), nil
}

func loadEntries(path string) ([]Entry, error) {
	return loadEntriesContext(context.Background(), path)
}

func loadEntriesContext(ctx context.Context, path string) ([]Entry, error) {
	root, err := os.OpenRoot(filepath.Dir(path))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer root.Close()
	file, err := boundedio.OpenRegularNoFollow(root, filepath.Base(path))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := boundedio.ReadAllContext(ctx, file, 4<<20)
	if err != nil {
		return nil, err
	}
	var entries []Entry
	if err := json.Unmarshal(data, &entries); err != nil {
		return nil, err
	}
	for _, entry := range entries {
		if !filepath.IsAbs(entry.Root) {
			return nil, errors.New("legacy registry contains a non-absolute project root")
		}
	}
	return sortedEntries(entries), nil
}

func importRegistry(ctx context.Context, db *sql.DB) error {
	var imported string
	err := db.QueryRowContext(ctx, `SELECT value FROM brain_workspace_meta WHERE key='registry_imported'`).Scan(&imported)
	if err == nil {
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	path, err := registryPath()
	if err != nil {
		return err
	}
	entries, err := loadEntriesContext(ctx, path)
	if err != nil {
		return err
	}
	home, err := BrainHome()
	if err != nil {
		return err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		root := entry.Root
		if canonical, err := canonicalDirectory(root); err == nil {
			root = canonical
		}
		key, keyErr := directoryIdentity(root)
		pid, err := opaqueID()
		if err != nil {
			return err
		}
		wid, err := opaqueID()
		if err != nil {
			return err
		}
		if keyErr != nil {
			key = "unavailable:" + wid
		}
		repoKey, adminKey := key, key
		common, admin, valid, _ := gitPaths(root)
		if valid {
			repoKey, err = directoryIdentity(common)
			if err != nil {
				return err
			}
			adminKey, err = directoryIdentity(admin)
			if err != nil {
				return err
			}
		}
		policy, _ := json.Marshal(Policy{MemoryEnabled: true})
		_, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO brain_projects(project_id,repo_key,name,policy_json,created_at,ai) VALUES(?,?,?,?,?,?)`, pid, repoKey, filepath.Base(root), string(policy), entry.CreatedAt, entry.AI)
		if err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT project_id FROM brain_projects WHERE repo_key=?`, repoKey).Scan(&pid); err != nil {
			return err
		}
		legacy, legacyDB := "", ""
		if info, err := os.Lstat(filepath.Join(root, Dir)); err == nil && info.IsDir() {
			legacy = filepath.Join(root, Dir)
			legacyDB = filepath.Join(legacy, "index.db")
		} else if valid && admin != common {
			candidate := filepath.Join(filepath.Dir(common), Dir)
			if info, err := os.Lstat(candidate); err == nil && info.IsDir() {
				legacy = candidate
			}
			legacyDB = filepath.Join(admin, "prowl", "index.db")
		}
		scopes, _ := json.Marshal(addScope(addScope(nil, entry.Root), root))
		roots, _ := json.Marshal(addRoot(addRoot(nil, entry.Root), root))
		_, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO brain_worktrees(worktree_id,project_id,root,root_key,admin_key,legacy_path,legacy_db,scopes_json,roots_json,memory_root) VALUES(?,?,?,?,?,?,?,?,?,?)`, wid, pid, root, key, adminKey, legacy, legacyDB, string(scopes), string(roots), defaultMemoryRoot(home, pid, wid))
		if err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO brain_workspace_meta(key,value) VALUES('registry_imported','1')`); err != nil {
		return err
	}
	return tx.Commit()
}

func legacyProjects(ctx context.Context) ([]ProjectInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	path, err := registryPath()
	if err != nil {
		return nil, err
	}
	entries, err := loadEntriesContext(ctx, path)
	if err != nil {
		return nil, err
	}
	out := make([]ProjectInfo, 0, len(entries))
	for _, entry := range entries {
		info, err := os.Stat(entry.Root)
		out = append(out, ProjectInfo{Root: entry.Root, Name: filepath.Base(entry.Root), Available: err == nil && info.IsDir(), Policy: Policy{MemoryEnabled: true}})
	}
	return out, nil
}

// Register explicitly attaches root and updates its legacy AI display setting.
func Register(root string, ai bool) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	w, err := AttachContext(ctx, root)
	if err != nil {
		return err
	}
	db, _, closeAll, err := openCatalog(ctx, true)
	if err != nil {
		return err
	}
	defer closeAll()
	_, err = db.ExecContext(ctx, `UPDATE brain_projects SET ai=? WHERE project_id=?`, ai, w.ProjectID)
	return err
}

// Remove unregisters visibility only. Canonical notes, indexes and identity are
// retained, including when source roots are temporarily unavailable.
func Remove(root string) (bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	abs, err := filepath.Abs(root)
	if err != nil {
		return false, err
	}
	if canonical, err := canonicalDirectory(abs); err == nil {
		abs = canonical
	}
	home, err := BrainHome()
	if err != nil {
		return false, err
	}
	if _, err := os.Stat(filepath.Join(home, "brain.db")); errors.Is(err, os.ErrNotExist) {
		path, err := registryPath()
		if err != nil {
			return false, err
		}
		entries, err := loadEntriesContext(ctx, path)
		if err != nil {
			return false, err
		}
		found := false
		for _, entry := range entries {
			if entry.Root == abs {
				found = true
			}
		}
		if !found {
			return false, nil
		}
	}
	db, _, closeAll, err := openCatalog(ctx, true)
	if err != nil {
		return false, err
	}
	defer closeAll()
	result, err := db.ExecContext(ctx, `UPDATE brain_worktrees SET registered=0 WHERE root=? AND registered=1`, abs)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n != 0, err
}

// List is noncreating and does not discard unavailable projects or memory.
func List() ([]Entry, error) {
	ctx := context.Background()
	db, _, closeAll, err := openCatalog(ctx, false)
	if errors.Is(err, os.ErrNotExist) {
		path, err := registryPath()
		if err != nil {
			return nil, err
		}
		return loadEntries(path)
	}
	if err != nil {
		return nil, err
	}
	defer closeAll()
	rows, err := db.QueryContext(ctx, `SELECT w.root,p.created_at,p.ai FROM brain_projects p JOIN brain_worktrees w ON w.project_id=p.project_id WHERE w.registered=1 ORDER BY w.root`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	entries := []Entry{}
	for rows.Next() {
		var entry Entry
		if err := rows.Scan(&entry.Root, &entry.CreatedAt, &entry.AI); err != nil {
			return nil, err
		}
		entries = append(entries, entry)
	}
	return sortedEntries(entries), rows.Err()
}
