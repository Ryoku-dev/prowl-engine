package gitevidence

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/neur0map/prowl/internal/evidence"
)

const (
	commandBytes     = 8 << 20
	metadataBytes    = 1 << 20
	maxItems         = 1000
	operationTimeout = 15 * time.Second
)

var (
	ErrUnavailable = errors.New("git evidence unavailable")
	ErrOutputLimit = errors.New("git evidence capture limit exceeded")
	ErrUntracked   = errors.New("path absent at pinned revision")
	ErrUnsupported = errors.New("unsupported evidence source")
	ErrAmbiguous   = errors.New("ambiguous symbol at pinned revision")
	ErrInvalid     = errors.New("invalid git evidence request")
)

// CoverageForError preserves incomplete outcomes instead of making them look
// like an authoritative empty search. Raw Git diagnostics are never returned.
func CoverageForError(err error) evidence.Coverage {
	reason := "unavailable"
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		reason = "timeout"
	case errors.Is(err, context.Canceled):
		reason = "cancelled"
	case errors.Is(err, ErrOutputLimit):
		reason = "capture_limit"
	case errors.Is(err, ErrUntracked):
		reason = "untracked_or_absent"
	case errors.Is(err, ErrUnsupported):
		reason = "unsupported"
	case errors.Is(err, ErrAmbiguous):
		reason = "ambiguous_symbol"
	case errors.Is(err, ErrInvalid):
		reason = "invalid_request"
	}
	return evidence.Coverage{Complete: false, Reason: reason}
}

// Repository has no configurable command runner or flags. Its private reader
// accepts only the fixed invocations in this package; callers supply data only.
type Repository struct {
	snapshot Snapshot
	prefix   string
}

func (r *Repository) Snapshot() Snapshot { return r.snapshot }

func bounded(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, operationTimeout)
}

// Open resolves ref (HEAD when empty) once. Later reads use only exact object
// IDs; a concurrent branch movement cannot mix revisions. root may be a nested
// project or a linked worktree. Returned paths remain relative to that root.
func Open(ctx context.Context, root, ref string) (*Repository, error) {
	ctx, cancel := bounded(ctx)
	defer cancel()
	absolute, err := filepath.Abs(root)
	if err != nil {
		return nil, ErrInvalid
	}
	r := &Repository{snapshot: Snapshot{Root: absolute, RequestedRef: ref}}
	top, err := r.run(ctx, metadataBytes, "rev-parse", "--show-toplevel")
	if err != nil {
		return nil, err
	}
	topPath := strings.TrimSuffix(string(top), "\n")
	prefix, err := filepath.Rel(topPath, absolute)
	if err != nil || prefix == ".." || strings.HasPrefix(prefix, ".."+string(filepath.Separator)) {
		return nil, ErrInvalid
	}
	r.snapshot.Root = topPath
	if prefix != "." {
		r.prefix = filepath.ToSlash(prefix) + "/"
	}
	if ref == "" {
		ref = "HEAD"
		r.snapshot.RequestedRef = ref
	}
	if strings.IndexByte(ref, 0) >= 0 || len(ref) > 4096 {
		return nil, ErrInvalid
	}
	oid, err := r.run(ctx, metadataBytes, "rev-parse", "--verify", "--end-of-options", ref+"^{commit}")
	if err != nil {
		return nil, err
	}
	r.snapshot.Revision = strings.TrimSuffix(string(oid), "\n")
	if !validOID(r.snapshot.Revision) {
		return nil, ErrUnavailable
	}
	tree, err := r.run(ctx, metadataBytes, "rev-parse", "--verify", r.snapshot.Revision+"^{tree}")
	if err != nil {
		return nil, err
	}
	r.snapshot.Tree = strings.TrimSuffix(string(tree), "\n")
	if !validOID(r.snapshot.Tree) {
		return nil, ErrUnavailable
	}
	shallow, err := r.run(ctx, metadataBytes, "rev-parse", "--is-shallow-repository")
	if err != nil {
		return nil, err
	}
	switch string(shallow) {
	case "true\n":
		r.snapshot.Shallow = true
	case "false\n":
	default:
		return nil, ErrUnavailable
	}
	return r, nil
}

func validOID(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	for _, c := range s {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

func (r *Repository) literalPath(p string) (string, error) {
	// Reject escapes, not unusual literal names. In particular colons, tabs,
	// newlines, leading dashes and Git pathspec magic remain ordinary bytes.
	if p == "" || strings.IndexByte(p, 0) >= 0 || len(p) > 16384 || path.IsAbs(p) || filepath.IsAbs(p) {
		return "", ErrInvalid
	}
	if filepath.VolumeName(p) != "" {
		return "", ErrInvalid
	}
	clean := path.Clean(filepath.ToSlash(p))
	if clean == ".." || strings.HasPrefix(clean, "../") {
		return "", ErrInvalid
	}
	if clean == "." && r.prefix != "" {
		return strings.TrimSuffix(r.prefix, "/"), nil
	}
	return r.prefix + clean, nil
}

func itemLimit(n int) int {
	if n <= 0 {
		return 10
	}
	if n > maxItems {
		return maxItems
	}
	return n
}

// cappedCapture never retains more than its private ceiling. Cancel kills Git
// on overflow, including a process still writing a very large single record.
type cappedCapture struct {
	body      bytes.Buffer
	remaining int
	cancel    context.CancelFunc
	overflow  bool
}

func (w *cappedCapture) Write(p []byte) (int, error) {
	if len(p) > w.remaining {
		w.overflow = true
		w.cancel()
		return 0, ErrOutputLimit
	}
	w.remaining -= len(p)
	return w.body.Write(p)
}

func (r *Repository) run(ctx context.Context, limit int, args ...string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	child, cancel := context.WithCancel(ctx)
	defer cancel()
	fixed := []string{"--no-pager", "--no-optional-locks", "--no-replace-objects", "--literal-pathspecs", "-C", r.snapshot.Root}
	for _, cfg := range []string{
		"protocol.allow=never", "protocol.ext.allow=never", "credential.helper=", "core.askPass=", "core.sshCommand=",
		"core.fsmonitor=false", "core.hooksPath=" + os.DevNull, "core.pager=cat", "core.editor=false", "core.quotePath=true",
		"diff.external=", "diff.renames=false", "diff.ignoreSubmodules=all", "diff.algorithm=myers", "diff.indentHeuristic=false",
		"log.showSignature=false", "log.decorate=false", "color.ui=false", "gc.auto=0", "maintenance.auto=false",
		"uploadpack.packObjectsHook=", "core.commitGraph=false", "core.multiPackIndex=false",
		"core.attributesFile=" + os.DevNull, "diff.orderFile=" + os.DevNull, "mailmap.file=" + os.DevNull, "mailmap.blob=",
		"blame.ignoreRevsFile=", "blame.blankBoundary=false", "blame.showRoot=false", "log.mailmap=false",
		"log.follow=false", "log.showRoot=true", "log.diffMerges=separate",
	} {
		fixed = append(fixed, "-c", cfg)
	}
	var view blameView
	if len(args) > 0 && args[0] == "blame" {
		var err error
		view, err = r.openBlameView(ctx)
		if err != nil {
			return nil, err
		}
		defer os.RemoveAll(view.directory)
		fixed = append(fixed, "--git-dir="+view.directory, "--bare")
	}
	fixed = append(fixed, args...)
	cmd := exec.CommandContext(child, "git", fixed...)
	// No inherited Git, trace, proxy, askpass, dynamic loader, shell startup,
	// config injection or transport environment. PATH selects the installed Git.
	for _, name := range []string{"PATH", "SystemRoot", "SYSTEMROOT", "WINDIR"} {
		if v, ok := os.LookupEnv(name); ok {
			cmd.Env = append(cmd.Env, name+"="+v)
		}
	}
	if view.directory != "" {
		// These paths come from Git's own metadata lookup, never caller
		// environment. Linked worktrees share the original object database
		// and shallow boundary; private metadata supplies no hooks or refs.
		cmd.Env = append(cmd.Env, "GIT_OBJECT_DIRECTORY="+view.objects, "GIT_SHALLOW_FILE="+view.shallow)
	}
	cmd.Env = append(cmd.Env, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0", "GIT_NO_LAZY_FETCH=1", "GIT_ATTR_NOSYSTEM=1",
		"GIT_PAGER=cat", "PAGER=cat", "GIT_GRAFT_FILE="+os.DevNull, "LC_ALL=C", "TZ=UTC")
	stdout := &cappedCapture{remaining: limit, cancel: cancel}
	stderr := &cappedCapture{remaining: 64 << 10, cancel: cancel}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	cmd.WaitDelay = time.Second
	err := cmd.Run()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if stdout.overflow || stderr.overflow {
		return nil, ErrOutputLimit
	}
	if err != nil {
		return nil, ErrUnavailable
	}
	return stdout.body.Bytes(), nil
}

func (r *Repository) coverage(historical bool) evidence.Coverage {
	c := evidence.Coverage{Complete: true}
	if historical && r.snapshot.Shallow {
		c.Complete = false
		c.Reason = "shallow"
	}
	return c
}

func fail(c *evidence.Coverage, err error) {
	old := *c
	*c = CoverageForError(err)
	c.Scope = old.Scope
	c.Scanned = old.Scanned
	c.Matched = old.Matched
	c.Skipped = old.Skipped
}
func limited(c *evidence.Coverage) { c.Complete = false; c.Reason = "limit" }

func (r *Repository) source(p string, start, end int, hash string) evidence.Source {
	return evidence.Source{Kind: "git", URI: "git:" + r.snapshot.Revision + ":" + r.prefix + p, Revision: r.snapshot.Revision,
		Path: p, StartLine: start, EndLine: end, SHA256: hash, Trust: "repository-content"}
}

// blob reads raw committed bytes only. Symlinks/gitlinks are not source files;
// no worktree filters, textconv, symlink traversal or LFS hydration is involved.
func (r *Repository) blob(ctx context.Context, p string) ([]byte, error) {
	full, err := r.literalPath(p)
	if err != nil {
		return nil, err
	}
	entry, err := r.run(ctx, metadataBytes, "ls-tree", "-z", r.snapshot.Revision, "--", full)
	if err != nil {
		return nil, err
	}
	if len(entry) == 0 {
		return nil, ErrUntracked
	}
	header, name, ok := bytes.Cut(bytes.TrimSuffix(entry, []byte{0}), []byte{'\t'})
	fields := strings.Fields(string(header))
	if !ok || string(name) != full || len(fields) != 3 || !validOID(fields[2]) {
		return nil, ErrUnsupported
	}
	if fields[1] != "blob" || fields[0] != "100644" && fields[0] != "100755" {
		return nil, ErrUnsupported
	}
	size, err := r.run(ctx, metadataBytes, "cat-file", "-s", fields[2])
	if err != nil {
		return nil, err
	}
	n, err := strconv.ParseInt(strings.TrimSpace(string(size)), 10, 64)
	if err != nil || n < 0 {
		return nil, ErrUnavailable
	}
	if n > commandBytes {
		return nil, ErrOutputLimit
	}
	body, err := r.run(ctx, commandBytes, "cat-file", "blob", fields[2])
	if err != nil {
		return nil, err
	}
	if int64(len(body)) != n {
		return nil, fmt.Errorf("%w: object length", ErrUnavailable)
	}
	if bytes.IndexByte(body, 0) >= 0 {
		return nil, ErrUnsupported
	}
	firstLine, _, _ := bytes.Cut(body, []byte{'\n'})
	if bytes.Equal(bytes.TrimSuffix(firstLine, []byte{'\r'}), []byte("version https://git-lfs.github.com/spec/v1")) {
		return nil, ErrUnsupported
	}
	return body, nil
}
