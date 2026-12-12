package remotegit

import (
	"context"
	"errors"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/neur0map/prowl/internal/remotegit/object"
)

func selectedPaths(ctx context.Context, paths []string, limits Limits) ([]string, error) {
	paths, err := pathsForRead(ctx, paths, limits)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, p := range paths {
		covered := false
		if len(out) > 0 {
			covered = strings.HasPrefix(p, out[len(out)-1]+"/")
		}
		if !covered {
			out = append(out, p)
		}
	}
	return out, nil
}

// Materialize creates plain, non-executable, private files. Symlinks, gitlinks,
// binary data and LFS pointer text are reported but never followed or hydrated.
// Callers must propagate IndexCoverage when indexing this directory.
func (r *Repository) Materialize(ctx context.Context, request MaterializeRequest) (result MaterializeResult, err error) {
	op := r.client.operation(ctx)
	defer op.cancel()
	result.Result = r.result(nil)
	defer func() {
		result.Cost = op.cost
		resultError(&result.Result, err)
		result.IndexCoverage = result.Coverage
		if !request.Full {
			result.IndexCoverage.Complete = false
			if result.IndexCoverage.Reason == "" {
				result.IndexCoverage.Reason = "selected-source"
			}
		}
		if err != nil && result.Directory != "" {
			_ = result.Cleanup()
		}
	}()
	if request.Full && len(request.Paths) > 0 {
		return result, errors.New("select Full or Paths, not both")
	}
	if !request.Full && len(request.Paths) == 0 {
		return result, errors.New("materialization requires explicit selected Paths or Full")
	}
	var scopes []string
	if request.Full {
		scopes = []string{""}
	} else {
		scopes, err = selectedPaths(op.ctx, request.Paths, op.limits)
		if err != nil {
			return result, err
		}
	}
	result.Coverage.Scope = scopes
	parent := request.ScratchDir
	if parent != "" {
		root, e := privateRoot(parent)
		if e != nil {
			return result, e
		}
		root.Close()
	}
	directory, err := os.MkdirTemp(parent, "prowl-git-")
	if err != nil {
		return result, err
	}
	result.Directory = directory
	result.cleanupDir = directory
	root, err := os.OpenRoot(directory)
	if err != nil {
		return result, err
	}
	defer root.Close()
	var writtenBytes int64
	for _, scope := range scopes {
		w, e := r.walker(op, scope, true, continuation{})
		if e != nil {
			if isLimit(e) {
				resultError(&result.Result, e)
				return result, nil
			}
			return result, e
		}
		for {
			entry, ok, e := w.next()
			if e != nil {
				if isLimit(e) {
					resultError(&result.Result, e)
					return result, nil
				}
				return result, e
			}
			if !ok {
				break
			}
			if entry.Kind == "tree" {
				continue
			}
			result.Available++
			result.Coverage.Scanned++
			if entry.Kind != "file" {
				skip(&result.Result, entry.Kind)
				continue
			}
			blobs, e := r.blobs(op, []Entry{entry})
			if e != nil {
				if isLimit(e) {
					resultError(&result.Result, e)
					return result, nil
				}
				return result, e
			}
			oid, _ := object.ParseOID(entry.OID)
			data := blobs[oid].Data
			if flags := flagsFor(data, entry.Kind); len(flags) > 0 {
				skip(&result.Result, flags[0])
				continue
			}
			if int64(len(data)) > op.limits.MaxOutputBytes-writtenBytes {
				partial(&result.Result, "limit-materialized-bytes")
				return result, nil
			}
			if err = safePath(entry.Path, false); err != nil {
				return result, err
			}
			parent := path.Dir(entry.Path)
			if parent != "." {
				if err = root.MkdirAll(filepath.FromSlash(parent), 0700); err != nil {
					return result, err
				}
			}
			file, e := root.OpenFile(filepath.FromSlash(entry.Path), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
			if e != nil {
				return result, e
			}
			_, e = file.Write(data)
			closeErr := file.Close()
			if e != nil {
				return result, e
			}
			if closeErr != nil {
				return result, closeErr
			}
			writtenBytes += int64(len(data))
			result.Materialized++
			result.Coverage.Matched++
		}
	}
	// Stable caller-visible scope order, independent of request ordering.
	sort.Strings(result.Coverage.Scope)
	return result, nil
}

// MaterializeResult deliberately carries no implicit "indexed" count: only the
// host indexer knows what it accepted. Available/Materialized count observed
// members; an incomplete traversal does not claim to know the repository total.
