package knowledge

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// NotebookTransferPlan lists exact manifest-owned files, never vault contents.
// Collisions includes an occupied manifest, unsafe ancestor, or occupied note.
type NotebookTransferPlan struct {
	Source      string
	Destination string
	Paths       []string
	Collisions  []string
}

type notebookTransfer struct {
	Source      string            `json:"source"`
	Destination string            `json:"destination"`
	ID          string            `json:"id"`
	Phase       string            `json:"phase"`
	Files       map[string]string `json:"files"`
}

func (t *notebookTransfer) validate() error {
	if !filepath.IsAbs(t.Source) || !filepath.IsAbs(t.Destination) || filepath.Clean(t.Source) != t.Source || filepath.Clean(t.Destination) != t.Destination || len(t.ID) != 32 || len(t.Files) > maxNotebookNotes || t.Files == nil || (t.Phase != "copying" && t.Phase != "published") {
		return errors.New("invalid notebook transfer journal")
	}
	for path, hash := range t.Files {
		if err := notebookPath(path); err != nil {
			return err
		}
		if len(hash) != 64 {
			return errors.New("invalid notebook transfer hash")
		}
	}
	return nil
}

func notebookDistinct(source, destination string) error {
	if source == destination || strings.HasPrefix(source, destination+string(filepath.Separator)) || strings.HasPrefix(destination, source+string(filepath.Separator)) {
		return errors.New("notebook transfer roots must be disjoint")
	}
	return nil
}

func notebookLockPair(ctx context.Context, a, b *Notebook) (func(), error) {
	ai, err := a.root.Stat(".")
	if err != nil {
		return nil, err
	}
	bi, err := b.root.Stat(".")
	if err != nil {
		return nil, err
	}
	if os.SameFile(ai, bi) {
		return nil, ErrNotebookCollision
	}
	if a.path > b.path {
		a, b = b, a
	}
	first, err := lockRootDirectory(ctx, a.root)
	if err != nil {
		return nil, err
	}
	second, err := lockRootDirectory(ctx, b.root)
	if err != nil {
		first()
		return nil, err
	}
	return func() { second(); first() }, nil
}

func (n *Notebook) checkBinding(ctx context.Context) error {
	current, err := notebookOpenAbsolute(ctx, n.path, false)
	if err != nil {
		return err
	}
	defer current.Close()
	before, err := n.root.Stat(".")
	if err != nil {
		return err
	}
	after, err := current.Stat(".")
	if err != nil {
		return err
	}
	if !os.SameFile(before, after) {
		return ErrProjectBindingChanged
	}
	return nil
}

func notebookDestination(ctx context.Context, source *Notebook, path string, create bool) (*Notebook, error) {
	if err := notebookDistinct(source.path, path); err != nil {
		return nil, err
	}
	root, err := notebookOpenAbsolute(ctx, path, create)
	if err != nil {
		return nil, err
	}
	return &Notebook{root: root, path: path, repository: NewPinnedRepository(root, source.repository.Codec)}, nil
}

func notebookCollision(ctx context.Context, root *os.Root, path string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	parent, base, err := notebookParent(ctx, root, path, false)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		return true, nil
	}
	defer parent.Close()
	_, err = parent.Lstat(base)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func notebookPreview(ctx context.Context, source, destination *Notebook, m *notebookManifest) (*NotebookTransferPlan, error) {
	plan := &NotebookTransferPlan{Source: source.path, Destination: destination.path, Paths: notebookPaths(m)}
	occupied, err := notebookCollision(ctx, destination.root, notebookManifestName)
	if err != nil {
		return nil, err
	}
	if occupied {
		plan.Collisions = append(plan.Collisions, notebookManifestName)
	}
	for _, path := range plan.Paths {
		if _, _, _, err := source.owned(ctx, m, path); err != nil {
			return nil, err
		}
		occupied, err := notebookCollision(ctx, destination.root, path)
		if err != nil {
			return nil, err
		}
		if occupied {
			plan.Collisions = append(plan.Collisions, path)
		}
	}
	return plan, nil
}

// PreviewRelocation is read-only and requires an existing dedicated destination
// subtree. It does not enumerate that subtree or its enclosing vault.
func (n *Notebook) PreviewRelocation(ctx context.Context, destination string) (*NotebookTransferPlan, error) {
	dest, err := notebookDestination(ctx, n, destination, false)
	if err != nil {
		return nil, err
	}
	defer dest.Close()
	unlock, err := notebookLockPair(ctx, n, dest)
	if err != nil {
		return nil, err
	}
	defer unlock()
	m, err := n.load(ctx)
	if err != nil {
		return nil, err
	}
	if m.Retired != "" {
		return nil, ErrNotebookRetired
	}
	if m.Transfer != nil || m.Pending != nil {
		return nil, ErrNotebookMoving
	}
	return notebookPreview(ctx, n, dest, m)
}

// Export makes an explicitly selected, non-managed snapshot of owned OKF notes.
// It is not a bound/editable notebook mirror. All collisions are checked before
// any note is copied. Cancellation may leave a private partial snapshot; it never
// overwrites even byte-identical existing destination files on a subsequent call.
func (n *Notebook) Export(ctx context.Context, destination string, paths []string) error {
	if len(paths) == 0 {
		return errors.New("explicit nonempty notebook selection required")
	}
	dest, err := notebookDestination(ctx, n, destination, true)
	if err != nil {
		return err
	}
	defer dest.Close()
	unlock, err := notebookLockPair(ctx, n, dest)
	if err != nil {
		return err
	}
	defer unlock()
	m, err := n.load(ctx)
	if err != nil {
		return err
	}
	if m.Retired != "" {
		return ErrNotebookRetired
	}
	if m.Transfer != nil {
		return ErrNotebookMoving
	}
	if err := n.recoverMutation(ctx, m); err != nil {
		return err
	}
	selected, err := notebookSelection(m, paths)
	if err != nil {
		return err
	}
	// An existing notebook is not an export sink, even for non-overlapping paths.
	occupied, err := notebookCollision(ctx, dest.root, notebookManifestName)
	if err != nil {
		return err
	}
	if occupied {
		return ErrNotebookCollision
	}
	for _, path := range selected {
		if _, _, _, err := n.owned(ctx, m, path); err != nil {
			return err
		}
		occupied, err := notebookCollision(ctx, dest.root, path)
		if err != nil {
			return err
		}
		if occupied {
			return fmt.Errorf("%w: %s", ErrNotebookCollision, path)
		}
	}
	if err := dest.root.Chmod(".", 0700); err != nil {
		return err
	}
	for _, path := range selected {
		_, data, _, err := n.owned(ctx, m, path)
		if err != nil {
			return err
		}
		occupied, err := notebookCollision(ctx, dest.root, path)
		if err != nil {
			return err
		}
		if occupied {
			return ErrNotebookCollision
		}
		if err := notebookCreate(ctx, dest.root, path, data); err != nil {
			return err
		}
		copied, err := notebookRead(ctx, dest.root, path)
		if err != nil {
			return err
		}
		if notebookHash(copied) != notebookHash(data) {
			return ErrNotebookConflict
		}
	}
	return nil
}

// Relocate copies/verifies canonical notes into a dedicated existing subtree,
// then invokes publish to atomically change a caller-owned registry pointer.
// publish MUST be an idempotent compare-and-publish(oldRoot,newRoot): a crash can
// occur after it commits but before this journal records success. A publish error
// leaves both roots blocked and recoverable by retrying this same operation.
// No callback means no relocation. It is never a general vault import/sync API.
//
// Until publication staging copies cannot be opened for notebook operations.
// After publication the old root is permanently retired, and only the returned
// notebook is editable. Source cleanup is journaled and resumable. Unowned files
// and directories (including .obsidian) are never read, removed, or rewritten.
func (n *Notebook) Relocate(ctx context.Context, destination string, publish func(context.Context, string, string) error) (*Notebook, error) {
	if publish == nil {
		return nil, errors.New("relocation requires an atomic registry publication callback")
	}
	dest, err := notebookDestination(ctx, n, destination, false)
	if err != nil {
		return nil, err
	}
	keep := false
	defer func() {
		if !keep {
			dest.Close()
		}
	}()
	unlock, err := notebookLockPair(ctx, n, dest)
	if err != nil {
		return nil, err
	}
	defer unlock()
	m, err := n.load(ctx)
	if err != nil {
		return nil, err
	}
	if err := n.checkBinding(ctx); err != nil {
		return nil, err
	}
	if err := dest.checkBinding(ctx); err != nil {
		return nil, err
	}
	if m.Retired != "" && m.Retired != destination {
		return nil, ErrNotebookRetired
	}
	if m.Transfer == nil && m.Retired != "" {
		dm, err := dest.load(ctx)
		if err != nil {
			return nil, err
		}
		if dm.ID != m.ID || dm.Retired != "" {
			return nil, ErrNotebookConflict
		}
		if dm.Transfer != nil {
			t := dm.Transfer
			if t.Source != n.path || t.Destination != destination || t.ID != m.ID || t.Phase != "published" {
				return nil, ErrNotebookConflict
			}
			// Source cleanup and its retired tombstone are already durable.
			// A crash may still have left the destination blocked on this journal.
			dm.Transfer = nil
			if err := dest.save(ctx, dm); err != nil {
				return nil, err
			}
		}
		keep = true
		return dest, nil
	}
	if err := n.recoverMutation(ctx, m); err != nil {
		return nil, err
	}
	if m.Transfer == nil {
		plan, err := notebookPreview(ctx, n, dest, m)
		if err != nil {
			return nil, err
		}
		if len(plan.Collisions) != 0 {
			return nil, fmt.Errorf("%w: %s", ErrNotebookCollision, strings.Join(plan.Collisions, ", "))
		}
		t := &notebookTransfer{Source: n.path, Destination: destination, ID: m.ID, Phase: "copying", Files: map[string]string{}}
		for _, path := range plan.Paths {
			_, data, _, err := n.owned(ctx, m, path)
			if err != nil {
				return nil, err
			}
			t.Files[path] = notebookHash(data)
		}
		m.Transfer = t
		if err := n.save(ctx, m); err != nil {
			return nil, err
		}
	}
	t := m.Transfer
	if t.Source != n.path || t.Destination != destination || t.ID != m.ID {
		return nil, ErrNotebookMoving
	}
	dm, err := dest.load(ctx)
	if os.IsNotExist(err) {
		if t.Phase != "copying" {
			return nil, ErrNotebookConflict
		}
		// A previous attempt persisted the source journal but not the destination
		// manifest. Recheck every path; never adopt an unowned partial file.
		for path := range t.Files {
			occupied, err := notebookCollision(ctx, dest.root, path)
			if err != nil {
				return nil, err
			}
			if occupied {
				return nil, ErrNotebookCollision
			}
		}
		dm = &notebookManifest{Version: 1, ID: m.ID, Notes: m.Notes, Transfer: t}
		if err := dest.root.Chmod(".", 0700); err != nil {
			return nil, err
		}
		if err := dest.saveNew(ctx, dm); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	if dm.ID != m.ID || dm.Retired != "" || dm.Pending != nil {
		return nil, ErrNotebookCollision
	}
	if dm.Transfer != nil {
		if !notebookSameTransfer(dm.Transfer, t) || !notebookSameEntries(dm.Notes, m.Notes) {
			return nil, ErrNotebookConflict
		}
	} else if t.Phase != "published" {
		return nil, ErrNotebookConflict
	}
	paths := make([]string, 0, len(t.Files))
	for path := range t.Files {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	if t.Phase == "copying" {
		for _, path := range paths {
			_, data, _, err := n.owned(ctx, m, path)
			if err != nil {
				return nil, err
			}
			if notebookHash(data) != t.Files[path] {
				return nil, ErrNotebookConflict
			}
			copied, err := notebookRead(ctx, dest.root, path)
			if os.IsNotExist(err) {
				if err := notebookCreate(ctx, dest.root, path, data); err != nil {
					return nil, err
				}
				copied, err = notebookRead(ctx, dest.root, path)
			}
			if err != nil {
				return nil, err
			}
			if notebookHash(copied) != t.Files[path] {
				return nil, ErrNotebookConflict
			}
		}
		// Revalidate source and destination immediately before pointer publication.
		for _, path := range paths {
			for _, book := range []*Notebook{n, dest} {
				data, err := notebookRead(ctx, book.root, path)
				if err != nil {
					return nil, err
				}
				if notebookHash(data) != t.Files[path] {
					return nil, ErrNotebookConflict
				}
			}
		}
		if err := n.checkBinding(ctx); err != nil {
			return nil, err
		}
		if err := dest.checkBinding(ctx); err != nil {
			return nil, err
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := publish(ctx, n.path, destination); err != nil {
			return nil, err
		}
		t.Phase = "published"
		m.Retired = destination
		if err := n.save(ctx, m); err != nil {
			return nil, err
		}
	}
	if dm.Transfer != nil {
		for _, path := range paths {
			data, err := notebookRead(ctx, dest.root, path)
			if err != nil {
				return nil, err
			}
			if notebookHash(data) != t.Files[path] {
				return nil, ErrNotebookConflict
			}
		}
		// Keep the destination blocked, with a recovery trail back to the
		// source, until cleanup and the source tombstone are durable.
		dm.Transfer.Phase = "published"
		if err := dest.save(ctx, dm); err != nil {
			return nil, err
		}
	}
	for _, path := range paths {
		data, err := notebookRead(ctx, n.root, path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if notebookHash(data) != t.Files[path] {
			return nil, fmt.Errorf("%w: relocated source was edited: %s", ErrNotebookConflict, path)
		}
		if err := notebookRemove(ctx, n.root, path); err != nil {
			return nil, err
		}
	}
	m.Transfer = nil
	m.Notes = map[string]notebookEntry{}
	m.Retired = destination
	if err := n.save(ctx, m); err != nil {
		return nil, err
	}
	if dm.Transfer != nil {
		dm.Transfer = nil
		if err := dest.save(ctx, dm); err != nil {
			return nil, err
		}
	}
	keep = true
	return dest, nil
}

func notebookSameTransfer(a, b *notebookTransfer) bool {
	if a.Source != b.Source || a.Destination != b.Destination || a.ID != b.ID || len(a.Files) != len(b.Files) {
		return false
	}
	for path, hash := range a.Files {
		if b.Files[path] != hash {
			return false
		}
	}
	return true
}

func notebookSameEntries(a, b map[string]notebookEntry) bool {
	if len(a) != len(b) {
		return false
	}
	for path, entry := range a {
		if b[path] != entry {
			return false
		}
	}
	return true
}

// RecoverRelocation resumes from either endpoint, including a staging destination
// whose registry pointer was already published immediately before a crash.
// It returns this notebook when no transfer remains; the caller retains ownership
// of this handle in that case, otherwise owns the returned independent handle.
func (n *Notebook) RecoverRelocation(ctx context.Context, publish func(context.Context, string, string) error) (*Notebook, error) {
	unlock, err := lockRootDirectory(ctx, n.root)
	if err != nil {
		return nil, err
	}
	m, err := n.load(ctx)
	unlock()
	if err != nil {
		return nil, err
	}
	if m.Transfer == nil {
		if m.Retired != "" {
			return n.Relocate(ctx, m.Retired, publish)
		}
		return n, nil
	}
	t := m.Transfer
	if t.Source == n.path {
		return n.Relocate(ctx, t.Destination, publish)
	}
	source, err := OpenNotebook(ctx, t.Source, n.repository.Codec, false)
	if err != nil {
		return nil, err
	}
	defer source.Close()
	return source.Relocate(ctx, t.Destination, publish)
}
