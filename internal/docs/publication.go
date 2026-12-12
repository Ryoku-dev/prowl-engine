package docs

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gofrs/flock"
)

// Locks cover complete logical reads as well as publication, across both
// goroutines and prowl processes. Use the repo's portable lock implementation.
func lockCorpus(ctx context.Context, path string, exclusive bool) (func(), error) {
	var fileLock *flock.Flock
	if exclusive {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return nil, err
		}
		fileLock = flock.New(path)
	} else {
		// Readers must not create a missing corpus or lock file, including on
		// failure. Only publication establishes the lock they can borrow.
		fileLock = flock.New(path, flock.SetFlag(os.O_RDONLY))
	}
	var locked bool
	var err error
	if exclusive {
		locked, err = fileLock.TryLockContext(ctx, 10*time.Millisecond)
	} else {
		locked, err = fileLock.TryRLockContext(ctx, 10*time.Millisecond)
	}
	if err != nil {
		_ = fileLock.Close()
		return nil, err
	}
	if !locked {
		_ = fileLock.Close()
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("documentation generation lock not acquired")
	}
	return func() { _ = fileLock.Unlock() }, nil
}

func lockHome(ctx context.Context, home string, exclusive bool) (func(), error) {
	return lockCorpus(ctx, filepath.Join(home, ".publication.lock"), exclusive)
}

// activeRoot must be called under the home lock. Callers pin this one root for
// the entire operation, never independently resolving paths during a read.
func activeRoot(home string) (string, error) {
	data, err := os.ReadFile(filepath.Join(home, "CURRENT"))
	if os.IsNotExist(err) {
		return home, nil
	}
	if err != nil {
		return "", err
	}
	name := strings.TrimSpace(string(data))
	if !strings.HasPrefix(name, "gen-") || filepath.Base(name) != name || strings.ContainsAny(name, "/\\") {
		return "", fmt.Errorf("invalid documentation generation pointer")
	}
	root := filepath.Join(home, "generations", name)
	info, err := os.Lstat(root)
	if err != nil {
		return "", err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("invalid documentation generation directory")
	}
	return root, nil
}

func stageGeneration(ctx context.Context, home string) (stage, previous string, err error) {
	previous, err = activeRoot(home)
	if err != nil {
		return "", "", err
	}
	dir := filepath.Join(home, "generations")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", "", err
	}
	stage, err = os.MkdirTemp(dir, "gen-")
	if err != nil {
		return "", "", err
	}
	success := false
	created := stage
	defer func() {
		if !success {
			_ = os.RemoveAll(created)
		}
	}()
	for _, child := range []string{"sources", "quarantine"} {
		if err := linkTree(ctx, filepath.Join(previous, child), filepath.Join(stage, child)); err != nil {
			return "", "", err
		}
	}
	manifest, err := loadManifestAt(previous)
	if err != nil {
		return "", "", err
	}
	if err := manifest.saveAt(stage); err != nil {
		return "", "", err
	}
	if _, err := os.Stat(storePath(previous)); err == nil {
		// VACUUM INTO is a consistent SQLite snapshot, including committed WAL.
		// Copying index.db alone can silently lose committed rows.
		absolute, err := filepath.Abs(storePath(previous))
		if err != nil {
			return "", "", err
		}
		u := &url.URL{Scheme: "file", Path: absolute}
		q := u.Query()
		q.Set("mode", "ro")
		q.Set("_busy_timeout", "1000")
		u.RawQuery = q.Encode()
		db, err := sql.Open("sqlite3", u.String())
		if err != nil {
			return "", "", err
		}
		_, snapshotErr := db.ExecContext(ctx, "VACUUM INTO ?", storePath(stage))
		closeErr := db.Close()
		if snapshotErr != nil {
			return "", "", snapshotErr
		}
		if closeErr != nil {
			return "", "", closeErr
		}
	} else if !os.IsNotExist(err) {
		return "", "", err
	}
	success = true
	return stage, previous, nil
}

func linkTree(ctx context.Context, src, dst string) error {
	if _, err := os.Stat(src); os.IsNotExist(err) {
		return os.MkdirAll(dst, 0o700)
	} else if err != nil {
		return err
	}
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o700)
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("non-regular documentation cache entry %s", rel)
		}
		return os.Link(path, target)
	})
}

func publishGeneration(ctx context.Context, home, stage, previous string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := atomicFile(filepath.Join(home, "CURRENT"), []byte(filepath.Base(stage)+"\n"), 0o600); err != nil {
		return err
	}
	// Readers hold a shared home lock, and writers hold the exclusive lock, so
	// the previous generation cannot still be in use through these APIs.
	if previous != home {
		_ = os.RemoveAll(previous)
	}
	return nil
}

func atomicFile(path string, data []byte, mode fs.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".publish-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err := f.Chmod(mode); err != nil {
		f.Close()
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func siblingStage(destination string) (string, error) {
	if err := os.MkdirAll(filepath.Dir(destination), 0o700); err != nil {
		return "", err
	}
	return os.MkdirTemp(filepath.Dir(destination), ".crawl-")
}

// Direct Crawl callers get rollback-safe directory replacement. AddRemote
// invokes this inside an unpublished corpus generation, then publishes the
// source tree, manifest and complete index together with one pointer rename.
func publishCrawl(original, staged CrawlConfig) error {
	type replacement struct {
		destination, stage, backup string
		existed, installed         bool
	}
	pairs := []replacement{{destination: original.OutputDir, stage: staged.OutputDir}}
	if original.QuarantineDir != "" {
		pairs = append(pairs, replacement{destination: original.QuarantineDir, stage: staged.QuarantineDir})
	}
	rollback := func() error {
		var err error
		for i := len(pairs) - 1; i >= 0; i-- {
			p := &pairs[i]
			if p.installed {
				err = errors.Join(err, os.RemoveAll(p.destination))
			}
			if p.existed {
				err = errors.Join(err, os.Rename(p.backup, p.destination))
			}
		}
		return err
	}
	for i := range pairs {
		p := &pairs[i]
		backup, err := siblingStage(p.destination)
		if err != nil {
			return errors.Join(err, rollback())
		}
		if err := os.Remove(backup); err != nil {
			return errors.Join(err, rollback())
		}
		p.backup = backup
		if err := os.Rename(p.destination, backup); err == nil {
			p.existed = true
		} else if !os.IsNotExist(err) {
			return errors.Join(err, rollback())
		}
		if err := os.Rename(p.stage, p.destination); err != nil {
			return errors.Join(err, rollback())
		}
		p.installed = true
	}
	for _, p := range pairs {
		if p.existed {
			_ = os.RemoveAll(p.backup)
		}
	}
	return nil
}
