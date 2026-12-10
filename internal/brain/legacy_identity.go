package brain

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"github.com/neur0map/prowl/internal/boundedio"
	"github.com/neur0map/prowl/internal/workspace"
)

type legacyDBReceipt struct{ Path, Identity string }

func pinLegacyRoot(ctx context.Context, path, expected string) (*os.Root, string, error) {
	if e := ctx.Err(); e != nil {
		return nil, "", e
	}
	canonical, e := filepath.EvalSymlinks(path)
	if e != nil {
		return nil, "", e
	}
	if canonical != path {
		return nil, "", boundedio.ErrSymlink
	}
	root, e := os.OpenRoot(path)
	if e != nil {
		return nil, "", e
	}
	fail := func(e error) (*os.Root, string, error) { root.Close(); return nil, "", e }
	pinned, e := root.Stat(".")
	if e != nil {
		return fail(e)
	}
	id, e := workspace.ObjectIdentity(path)
	if e != nil {
		return fail(e)
	}
	current, e := os.Lstat(path)
	if e != nil {
		return fail(e)
	}
	if !os.SameFile(pinned, current) || expected != "" && expected != id {
		return fail(boundedio.ErrChangedIdentity)
	}
	return root, id, nil
}
func legacyDBReceipts(paths ...string) ([]legacyDBReceipt, error) {
	var out []legacyDBReceipt
	seen := map[string]bool{}
	for _, path := range paths {
		if path == "" || seen[path] {
			continue
		}
		seen[path] = true
		canonical, e := filepath.EvalSymlinks(path)
		if errors.Is(e, os.ErrNotExist) {
			continue
		}
		if e != nil {
			return nil, e
		}
		if canonical != path {
			return nil, boundedio.ErrSymlink
		}
		identity, e := workspace.ObjectIdentity(path)
		if e != nil {
			return nil, e
		}
		out = append(out, legacyDBReceipt{path, identity})
	}
	if len(out) == 0 {
		out = append(out, legacyDBReceipt{})
	}
	return out, nil
}

// Retain a rooted parent and the original file descriptor for the complete SQL
// deletion transaction. Every path recheck is compared with these pinned objects.
func pinLegacyDB(ctx context.Context, path, expected string) (func(), func() error, error) {
	if expected == "" {
		return nil, nil, ErrConflict
	}
	parent, _, e := pinLegacyRoot(ctx, filepath.Dir(path), "")
	if e != nil {
		return nil, nil, e
	}
	file, e := boundedio.OpenRegularNoFollow(parent, filepath.Base(path))
	if e != nil {
		parent.Close()
		return nil, nil, e
	}
	info, e := file.Stat()
	if e != nil {
		file.Close()
		parent.Close()
		return nil, nil, e
	}
	parentInfo, e := parent.Stat(".")
	if e != nil {
		file.Close()
		parent.Close()
		return nil, nil, e
	}
	closeAll := func() { file.Close(); parent.Close() }
	check := func() error {
		if e := ctx.Err(); e != nil {
			return e
		}
		currentParent, e := os.Lstat(filepath.Dir(path))
		if e != nil {
			return e
		}
		if !os.SameFile(parentInfo, currentParent) {
			return boundedio.ErrChangedIdentity
		}
		current, e := os.Lstat(path)
		if e != nil {
			return e
		}
		if !os.SameFile(info, current) {
			return boundedio.ErrChangedIdentity
		}
		identity, e := workspace.ObjectIdentity(path)
		if e != nil {
			return e
		}
		if identity != expected {
			return boundedio.ErrChangedIdentity
		}
		return nil
	}
	if e = check(); e != nil {
		closeAll()
		return nil, nil, e
	}
	return closeAll, check, nil
}
