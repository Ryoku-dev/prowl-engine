package workspace

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/neur0map/prowl/internal/boundedio"
	"github.com/neur0map/prowl/internal/store"
)

// The destination contains the receipt before it is atomically published. A
// crash before rename leaves only a disposable snapshot; after rename the
// receipt makes retry idempotent without replaying old retained output rows.
const receiptTable = `_prowl_workspace_migration`

// Anchor legacy reads at the filesystem volume, not the database's parent:
// every parent component must pass the same no-follow walk as the file itself.
// EvalSymlinks spelling is not a link test on Windows (it expands 8.3 names).
func legacyFileRoot(path string) (*os.Root, string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, "", err
	}
	volume := filepath.VolumeName(abs) + string(filepath.Separator)
	name, err := filepath.Rel(volume, abs)
	if err != nil {
		return nil, "", err
	}
	root, err := os.OpenRoot(volume)
	return root, name, err
}

func legacyFileInfo(path string) (os.FileInfo, error) {
	if path == "" {
		return nil, nil
	}
	root, name, err := legacyFileRoot(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer root.Close()
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		file, err := boundedio.OpenRegularNoFollow(root, name+suffix)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if err := file.Close(); err != nil {
			return nil, err
		}
	}
	file, err := boundedio.OpenRegularNoFollow(root, name)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return file.Stat()
}

func legacyDatabase(ctx context.Context, path string, immutable bool) (*sql.DB, os.FileInfo, error) {
	info, err := legacyFileInfo(path)
	if err != nil || info == nil {
		return nil, nil, err
	}
	dsn := sqliteDSN(path, "ro")
	if immutable {
		dsn += "&immutable=1"
	}
	db, err := sql.Open("sqlite3", dsn)
	if err != nil {
		return nil, nil, err
	}
	db.SetMaxOpenConns(1)
	var hasMeta int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type='table' AND name='meta'`).Scan(&hasMeta); err != nil {
		db.Close()
		return nil, nil, err
	}
	if hasMeta != 0 {
		var value string
		err := db.QueryRowContext(ctx, `SELECT value FROM meta WHERE key='schema_version'`).Scan(&value)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			db.Close()
			return nil, nil, err
		}
		if err == nil {
			version, err := strconv.Atoi(value)
			if err != nil || version < 0 {
				db.Close()
				return nil, nil, fmt.Errorf("invalid legacy schema version %q", value)
			}
			if version > store.SchemaVersion {
				db.Close()
				return nil, nil, fmt.Errorf("legacy schema version %d is newer than supported version %d", version, store.SchemaVersion)
			}
		}
	}
	return db, info, nil
}

func preflightLegacy(ctx context.Context, path string) error {
	_, err := preflightLegacySource(ctx, path)
	return err
}

// SQLite mode=ro still writes reader marks to SHM and may create WAL/SHM for a
// closed WAL database. Inspect a stable private copy when a journal exists;
// immutable is safe only when there are no journal contents to observe.
func preflightLegacySource(ctx context.Context, path string) (os.FileInfo, error) {
	return withPreflightTemp(func(dir string) (os.FileInfo, error) {
		return inspectLegacySource(ctx, path, dir)
	})
}

func withPreflightTemp(inspect func(string) (os.FileInfo, error)) (os.FileInfo, error) {
	// A large WAL can exhaust a small tmpfs. Retry from fresh descriptors
	// after the first snapshot is gone, keeping the same source checks.
	temp := os.TempDir()
	info, err := inspect(temp)
	if !errors.Is(err, syscall.ENOSPC) {
		return info, err
	}
	cache, cacheErr := os.UserCacheDir()
	if cacheErr != nil || !filepath.IsAbs(cache) || filepath.Clean(temp) == filepath.Clean(cache) {
		return nil, err
	}
	info, retryErr := inspect(cache)
	if retryErr != nil {
		return nil, errors.Join(err, retryErr)
	}
	return info, nil
}

func inspectLegacySource(ctx context.Context, path, scratch string) (result os.FileInfo, err error) {
	defer func() {
		if err != nil {
			err = fmt.Errorf("preflight legacy database %s: %w", path, err)
		}
	}()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	original, err := legacyFileInfo(path)
	if err != nil || original == nil {
		return nil, err
	}
	root, name, err := legacyFileRoot(path)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	rootInfo, err := root.Stat(filepath.Dir(name))
	if err != nil {
		return nil, err
	}
	type input struct {
		suffix string
		file   *os.File
		info   os.FileInfo
	}
	inputs := make([]input, 0, 4)
	defer func() {
		for _, input := range inputs {
			if input.file != nil {
				_ = input.file.Close()
			}
		}
	}()
	needsSnapshot := false
	for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
		file, err := boundedio.OpenRegularNoFollow(root, name+suffix)
		if errors.Is(err, os.ErrNotExist) && suffix != "" {
			inputs = append(inputs, input{suffix: suffix})
			continue
		}
		if err != nil {
			return nil, err
		}
		info, err := file.Stat()
		if err != nil {
			_ = file.Close()
			return nil, err
		}
		inputs = append(inputs, input{suffix, file, info})
		if suffix == "" && !os.SameFile(original, info) {
			return nil, boundedio.ErrChangedIdentity
		}
		if (suffix == "-wal" || suffix == "-journal") && info.Size() != 0 {
			needsSnapshot = true
		}
	}
	revalidate := func() error {
		currentRoot, err := root.Stat(filepath.Dir(name))
		if err != nil || !os.SameFile(rootInfo, currentRoot) {
			return errors.Join(boundedio.ErrChangedIdentity, err)
		}
		for _, input := range inputs {
			file, err := boundedio.OpenRegularNoFollow(root, name+input.suffix)
			if input.info == nil && errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return errors.Join(boundedio.ErrChangedIdentity, err)
			}
			current, statErr := file.Stat()
			closeErr := file.Close()
			if err := errors.Join(statErr, closeErr); err != nil || input.info == nil || !os.SameFile(input.info, current) {
				return errors.Join(boundedio.ErrChangedIdentity, err)
			}
			// SHM reader marks can change without a database commit. It is
			// never copied; SQLite rebuilds a private WAL index instead.
			if input.suffix != "-shm" && (input.info.Size() != current.Size() || !input.info.ModTime().Equal(current.ModTime())) {
				return boundedio.ErrChangedIdentity
			}
		}
		return nil
	}
	inspectionPath := path
	if needsSnapshot {
		// macOS commonly aliases /var to /private/var. Resolve only the
		// system temp parent, never the supplied database or its sidecars.
		tempRoot, err := canonicalDirectory(scratch)
		if err != nil {
			return nil, err
		}
		dir, err := os.MkdirTemp(tempRoot, "prowl-legacy-preflight-")
		if err != nil {
			return nil, err
		}
		defer os.RemoveAll(dir)
		inspectionPath = filepath.Join(dir, "index.db")
		buffer := make([]byte, 32*1024)
		for _, input := range inputs {
			if input.file == nil || input.suffix == "-shm" {
				continue
			}
			output, err := os.OpenFile(inspectionPath+input.suffix, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
			if err != nil {
				return nil, err
			}
			count, copyErr := io.CopyBuffer(struct{ io.Writer }{output}, io.LimitReader(legacyPreflightReader{ctx, input.file}, input.info.Size()), buffer)
			closeErr := output.Close()
			if err := errors.Join(copyErr, closeErr); err != nil {
				return nil, err
			}
			if count != input.info.Size() {
				return nil, boundedio.ErrChangedIdentity
			}
		}
	}
	if err := revalidate(); err != nil {
		return nil, err
	}
	db, _, schemaErr := legacyDatabase(ctx, inspectionPath, !needsSnapshot)
	if db != nil {
		_ = db.Close()
	}
	if err := revalidate(); err != nil {
		return nil, err
	}
	return original, schemaErr
}

type legacyPreflightReader struct {
	ctx  context.Context
	file *os.File
}

func (r legacyPreflightReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.file.Read(p)
}

func migrateLegacy(ctx context.Context, w *Workspace) error {
	if w.LegacyDB == "" {
		return nil
	}
	// Refuse future/corrupt state before creating legacy lock files or changing
	// an existing managed database. VACUUM itself remains context-cancellable.
	original, err := preflightLegacySource(ctx, w.LegacyDB)
	if err != nil {
		return err
	}
	if original == nil {
		return nil
	}
	locks := []string{filepath.Join(filepath.Dir(w.LegacyDB), "index-refresh.lock"), filepath.Join(w.Derived, "index-refresh.lock")}
	var unlocks []func()
	defer func() {
		for i := len(unlocks) - 1; i >= 0; i-- {
			unlocks[i]()
		}
	}()
	for _, path := range locks {
		unlock, err := lockContext(ctx, path)
		if err != nil {
			return err
		}
		unlocks = append(unlocks, unlock)
	}
	// A refresh may have completed while waiting for exclusion. Recheck schema
	// under the shared old writer lock before taking the coherent snapshot.
	source, current, err := legacyDatabase(ctx, w.LegacyDB, false)
	if err != nil {
		return err
	}
	if source != nil {
		defer source.Close()
	}
	if source == nil || !os.SameFile(original, current) {
		return boundedio.ErrChangedIdentity
	}
	sourceKey, err := fileIdentity(w.LegacyDB)
	if err != nil {
		return err
	}
	if info, err := os.Lstat(w.DB); err == nil {
		if !info.Mode().IsRegular() {
			return boundedio.ErrNonRegular
		}
		destination, err := sql.Open("sqlite3", sqliteDSN(w.DB, "ro"))
		if err != nil {
			return err
		}
		var receipt, receiptSource string
		err = destination.QueryRowContext(ctx, `SELECT worktree_id,source_key FROM `+receiptTable+` WHERE singleton=1`).Scan(&receipt, &receiptSource)
		_ = destination.Close()
		if err == nil && receipt == w.WorktreeID && receiptSource == sourceKey {
			journal := filepath.Join(w.Derived, "legacy-migration.json")
			if err := os.Remove(journal); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			return nil
		}
		return fmt.Errorf("%w: managed database is populated without this worktree's migration receipt", ErrIdentityConflict)
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	// A private journal identifies interrupted work without touching canonical
	// settings, notes, proposals, or retained source database bytes.
	journal := filepath.Join(w.Derived, "legacy-migration.json")
	manifest, _ := json.Marshal(struct {
		Source   string `json:"source"`
		Worktree string `json:"worktree_id"`
	}{w.LegacyDB, w.WorktreeID})
	if err := atomicPrivateFile(journal, manifest); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(w.Derived, ".legacy-snapshot-*.db")
	if err != nil {
		return err
	}
	name := tmp.Name()
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Remove(name); err != nil {
		return err
	}
	defer os.Remove(name)
	var sourceVersion int64
	if err := source.QueryRowContext(ctx, `PRAGMA data_version`).Scan(&sourceVersion); err != nil {
		return err
	}
	if _, err := source.ExecContext(ctx, `VACUUM INTO '`+strings.ReplaceAll(name, "'", "''")+`'`); err != nil {
		return err
	}
	if err := os.Chmod(name, 0o600); err != nil {
		return err
	}
	snapshot, err := sql.Open("sqlite3", sqliteDSN(name, "rw"))
	if err != nil {
		return err
	}
	defer snapshot.Close()
	if _, err := snapshot.ExecContext(ctx, `CREATE TABLE `+receiptTable+` (singleton INTEGER PRIMARY KEY CHECK(singleton=1),worktree_id TEXT NOT NULL,source TEXT NOT NULL,source_key TEXT NOT NULL); INSERT INTO `+receiptTable+` VALUES(1,?,?,?)`, w.WorktreeID, w.LegacyDB, sourceKey); err != nil {
		return err
	}
	var hasMeta int
	if err := snapshot.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type='table' AND name='meta'`).Scan(&hasMeta); err != nil {
		return err
	}
	if hasMeta != 0 {
		if _, err := snapshot.ExecContext(ctx, `DELETE FROM meta WHERE key IN ('index_version','index_state','cli_sig')`); err != nil {
			return err
		}
	}
	if err := snapshot.Close(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	now, err := os.Lstat(w.LegacyDB)
	if err != nil || !os.SameFile(current, now) {
		return errors.Join(boundedio.ErrChangedIdentity, err)
	}
	var currentVersion int64
	if err := source.QueryRowContext(ctx, `PRAGMA data_version`).Scan(&currentVersion); err != nil {
		return err
	}
	if currentVersion != sourceVersion {
		return boundedio.ErrChangedIdentity
	}
	file, err := os.OpenFile(name, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	err = file.Sync()
	_ = file.Close()
	if err != nil {
		return err
	}
	// Link publishes only into an absent name; even a non-cooperating writer
	// cannot have a newly populated destination silently replaced by rename.
	if err := os.Link(name, w.DB); err != nil {
		if errors.Is(err, os.ErrExist) {
			return errors.Join(ErrIdentityConflict, err)
		}
		return err
	}
	// Directory fsync makes the snapshot publication durable on supported hosts.
	dir, err := os.Open(w.Derived)
	if err != nil {
		return err
	}
	err = dir.Sync()
	_ = dir.Close()
	if err != nil {
		return err
	}
	return os.Remove(journal)
}

func atomicPrivateFile(path string, data []byte) error {
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer root.Close()
	if info, err := root.Lstat(filepath.Base(path)); err == nil && !info.Mode().IsRegular() {
		return boundedio.ErrNonRegular
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".workspace-*.tmp")
	if err != nil {
		return err
	}
	name := file.Name()
	defer os.Remove(name)
	if _, err := file.Write(data); err != nil {
		file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return root.Rename(filepath.Base(name), filepath.Base(path))
}

func invalidateDerived(ctx context.Context, w *Workspace) error {
	if err := preflightLegacy(ctx, w.DB); err != nil {
		return err
	}
	if _, err := os.Lstat(w.DB); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	unlock, err := lockContext(ctx, filepath.Join(w.Derived, "index-refresh.lock"))
	if err != nil {
		return err
	}
	defer unlock()
	db, err := sql.Open("sqlite3", sqliteDSN(w.DB, "rw"))
	if err != nil {
		return err
	}
	defer db.Close()
	var hasMeta int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type='table' AND name='meta'`).Scan(&hasMeta); err != nil {
		return err
	}
	if hasMeta != 0 {
		_, err = db.ExecContext(ctx, `DELETE FROM meta WHERE key IN ('index_version','index_state','cli_sig')`)
	}
	return err
}

func rebindLegacyReceipt(ctx context.Context, w *Workspace) error {
	if err := preflightLegacy(ctx, w.LegacyDB); err != nil {
		return err
	}
	if err := preflightLegacy(ctx, w.DB); err != nil {
		return err
	}
	if w.LegacyDB == "" {
		return nil
	}
	if _, err := os.Lstat(w.DB); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	key, err := fileIdentity(w.LegacyDB)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	unlock, err := lockContext(ctx, filepath.Join(w.Derived, "index-refresh.lock"))
	if err != nil {
		return err
	}
	defer unlock()
	db, err := sql.Open("sqlite3", sqliteDSN(w.DB, "rw"))
	if err != nil {
		return err
	}
	defer db.Close()
	var receipt string
	if err := db.QueryRowContext(ctx, `SELECT worktree_id FROM `+receiptTable+` WHERE singleton=1`).Scan(&receipt); err != nil {
		return ErrIdentityConflict
	}
	if receipt != w.WorktreeID {
		return ErrIdentityConflict
	}
	_, err = db.ExecContext(ctx, `UPDATE `+receiptTable+` SET source=?,source_key=? WHERE singleton=1`, w.LegacyDB, key)
	return err
}
