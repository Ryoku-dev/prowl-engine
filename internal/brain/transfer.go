package brain

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"syscall"
	"time"

	"github.com/gofrs/flock"
	"github.com/neur0map/prowl/internal/knowledge"
	"github.com/neur0map/prowl/internal/knowledge/okfv01"
	"github.com/neur0map/prowl/internal/workspace"
)

func (c *Catalog) policyGate(ctx context.Context) (func(), error) {
	f := flock.New(filepath.Join(c.home, "catalog.lock"))
	ok, e := f.TryLockContext(ctx, 5*time.Millisecond)
	if e != nil {
		return nil, e
	}
	if !ok {
		return nil, ctx.Err()
	}
	if e = os.Chmod(filepath.Join(c.home, "catalog.lock"), 0600); e != nil {
		f.Unlock()
		return nil, e
	}
	return func() { _ = f.Unlock() }, nil
}
func (c *Catalog) Export(ctx context.Context, req ExportRequest) (ExportResult, error) {
	var result ExportResult
	if !req.All && (len(req.Refs) == 0 || len(req.Refs) > 2048) || !filepath.IsAbs(req.Destination) || req.ResponseBytes < 0 {
		return result, ErrInvalid
	}
	s, e := normalizeSelection(req.Access.Selection, req.Access.Current)
	if e != nil {
		return result, e
	}
	if req.All && s.Mode == SelectCurrent {
		return result, ErrInvalid
	}
	if s.Mode == SelectCurrent {
		for _, r := range req.Refs {
			if r.Owner != req.Access.Current {
				return result, ErrInvalid
			}
		}
	}
	bindings, e := c.selected(ctx, req.Access.Current, s)
	if e != nil {
		return result, e
	}
	selected := map[Owner]Binding{}
	for _, b := range bindings {
		if allowed(b) {
			selected[b.Owner] = b
		}
	}
	if len(selected) == 0 && len(bindings) > 0 {
		return result, ErrPolicy
	}
	if req.All {
		refs, e := c.exportSelection(ctx, req.Access)
		if e != nil {
			return result, e
		}
		req.Refs = append(req.Refs, refs...)
		if len(req.Refs) == 0 {
			return result, nil
		}
	}
	owners := make([]Owner, 0, len(req.Refs))
	for _, r := range req.Refs {
		if _, ok := selected[r.Owner]; !ok {
			return result, ErrNotFound
		}
		owners = append(owners, r.Owner)
	}
	unlock, e := c.gate(ctx, owners...)
	if e != nil {
		return result, e
	}
	defer unlock()
	policyUnlock, e := c.policyGate(ctx)
	if e != nil {
		return result, e
	}
	defer policyUnlock()
	groups := map[Owner][]Memory{}
	seen := map[Ref]bool{}
	for _, ref := range req.Refs {
		if seen[ref] {
			continue
		}
		seen[ref] = true
		m, e := c.resolveMemory(ctx, GetRequest{Access: req.Access, Ref: ref})
		if e != nil {
			return result, e
		}
		b := selected[ref.Owner]
		_, raw, e := readCanonical(ctx, b, m.Note.Path)
		if e != nil || hash(raw) != m.Note.Hash {
			if e == nil {
				e = ErrConflict
			}
			return result, e
		}
		result.Bytes += len(raw)
		groups[ref.Owner] = append(groups[ref.Owner], m)
	}
	// Stage selected Notebook exports, then publish only into an absent or
	// explicitly empty dedicated subtree. Existing Markdown is never overwritten.
	existing, e := emptyExportDestination(req.Destination)
	if e != nil {
		return ExportResult{}, e
	}
	parent := filepath.Dir(req.Destination)
	resolved, e := filepath.EvalSymlinks(parent)
	if e != nil || resolved != parent {
		if e == nil {
			e = ErrInvalid
		}
		return ExportResult{}, e
	}
	stage, e := os.MkdirTemp(parent, ".prowl-export-")
	if e != nil {
		return ExportResult{}, e
	}
	published := false
	defer func() {
		if !published {
			_ = os.RemoveAll(stage)
		}
	}()
	ordered := make([]Owner, 0, len(groups))
	for o := range groups {
		ordered = append(ordered, o)
	}
	sort.Slice(ordered, func(i, j int) bool { return ownerKey(ordered[i]) < ownerKey(ordered[j]) })
	for _, o := range ordered {
		b := selected[o]
		current, e := c.binding(ctx, o)
		if e != nil {
			return ExportResult{}, e
		}
		if !allowed(current) || current.PolicyVersion != b.PolicyVersion {
			return ExportResult{}, ErrPolicy
		}
		n, e := knowledge.OpenNotebook(ctx, b.MemoryRoot, okfv01.Codec{}, false)
		if e != nil {
			return ExportResult{}, e
		}
		paths := make([]string, 0, len(groups[o]))
		for _, m := range groups[o] {
			paths = append(paths, m.Note.Path)
		}
		dest := filepath.Join(stage, o.ProjectID, o.WorktreeID)
		e = n.Export(ctx, dest, paths)
		n.Close()
		if e != nil {
			return ExportResult{}, e
		}
		result.Notes += len(paths)
	}
	for _, o := range ordered {
		for _, m := range groups[o] {
			_, raw, e := readCanonical(ctx, selected[o], m.Note.Path)
			if e != nil || hash(raw) != m.Note.Hash {
				if e == nil {
					e = ErrConflict
				}
				return ExportResult{}, e
			}
		}
	}
	if e = ctx.Err(); e != nil {
		return ExportResult{}, e
	}
	current, e := emptyExportDestination(req.Destination)
	if e != nil {
		return ExportResult{}, e
	}
	if existing == nil && current != nil || existing != nil && (current == nil || !os.SameFile(existing, current)) {
		return ExportResult{}, knowledge.ErrNotebookCollision
	}
	if req.ResponseBytes > 0 {
		raw, e := marshal(result)
		if e != nil {
			return ExportResult{}, e
		}
		if len(raw) > req.ResponseBytes {
			return ExportResult{}, ErrCapacity
		}
	}
	// os.Rename rejects every existing directory before reaching the kernel.
	// Native rename atomically replaces only an empty directory, so the checked
	// destination needs no removal window and a newly populated one fails closed.
	if e = syscall.Rename(stage, req.Destination); e != nil {
		return ExportResult{}, e
	}
	published = true
	return result, nil
}
func (c *Catalog) PreviewVault(ctx context.Context, req VaultRequest) (VaultPreview, error) {
	var result VaultPreview
	b, e := c.binding(ctx, req.Owner)
	if e != nil {
		return result, e
	}
	if !allowed(b) || b.Policy.Sensitive {
		return result, ErrPolicy
	}
	n, e := knowledge.OpenNotebook(ctx, b.MemoryRoot, okfv01.Codec{}, false)
	if e != nil {
		return result, e
	}
	defer n.Close()
	plan, e := n.PreviewRelocation(ctx, req.Destination)
	if e != nil {
		return result, e
	}
	return VaultPreview{Owner: req.Owner, Source: plan.Source, Destination: plan.Destination, Paths: plan.Paths, Collisions: plan.Collisions, PolicyVersion: b.PolicyVersion}, nil
}
func (c *Catalog) BindVault(ctx context.Context, req VaultRequest) (VaultResult, error) {
	return c.bindVault(ctx, req, false)
}
func (c *Catalog) bindVault(ctx context.Context, req VaultRequest, private bool) (VaultResult, error) {
	result := VaultResult{Owner: req.Owner}
	if _, ok := c.registry.(workspaceRegistry); !ok {
		return result, ErrInvalid
	}
	unlock, e := c.gate(ctx, req.Owner)
	if e != nil {
		return result, e
	}
	defer unlock()
	b, e := c.binding(ctx, req.Owner)
	if e != nil {
		return result, e
	}
	if b.MemoryRoot != req.Destination && !private && !allowed(b) {
		return result, ErrPolicy
	}
	n, e := knowledge.OpenNotebook(ctx, b.MemoryRoot, okfv01.Codec{}, c.canCreateNotebook(b, 1))
	if e != nil {
		return result, e
	}
	defer n.Close()
	publish := func(ctx context.Context, oldRoot, newRoot string) error {
		current, e := c.binding(ctx, req.Owner)
		if e != nil {
			return e
		}
		if current.MemoryRoot != newRoot && !allowed(current) && !(private && newRoot == req.Destination) {
			return ErrPolicy
		}
		return workspace.SetMemoryRootContext(ctx, req.Owner.ProjectID, req.Owner.WorktreeID, oldRoot, newRoot)
	}
	var recovered *knowledge.Notebook
	if private {
		recovered, e = c.privacyNotebook(ctx, b, n)
	} else {
		recovered, e = n.RecoverRelocation(ctx, publish)
	}
	if e != nil {
		return result, e
	}
	if recovered != n {
		defer recovered.Close()
		n = recovered
	}
	if n.Root() == req.Destination {
		result.MemoryRoot = n.Root()
		return result, nil
	}
	owned, e := n.Entries(ctx)
	if e != nil {
		return result, e
	}
	for _, entry := range owned {
		_, raw, e := n.ReadSnapshot(ctx, entry.Path)
		if e != nil {
			return result, e
		}
		if e = validateBytes(raw); e != nil {
			return result, e
		}
	}
	moved, e := n.Relocate(ctx, req.Destination, publish)
	if e != nil {
		return result, e
	}
	defer moved.Close()
	result.MemoryRoot = moved.Root()
	result.Notes = len(owned)
	return result, nil
}
func (c *Catalog) UnbindVault(ctx context.Context, owner Owner) (VaultResult, error) {
	if !validOwner(owner) {
		return VaultResult{}, ErrInvalid
	}
	destination := filepath.Join(c.home, "notes", "projects", owner.ProjectID, "worktrees", owner.WorktreeID)
	if e := privateDir(destination); e != nil {
		return VaultResult{}, e
	}
	return c.bindVault(ctx, VaultRequest{Owner: owner, Destination: destination}, true)
}
func emptyExportDestination(path string) (os.FileInfo, error) {
	info, e := os.Lstat(path)
	if errors.Is(e, os.ErrNotExist) {
		return nil, nil
	}
	if e != nil {
		return nil, e
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, knowledge.ErrNotebookCollision
	}
	resolved, e := filepath.EvalSymlinks(path)
	if e != nil || resolved != path {
		if e == nil {
			e = ErrInvalid
		}
		return nil, e
	}
	directory, e := os.Open(path)
	if e != nil {
		return nil, e
	}
	defer directory.Close()
	names, e := directory.Readdirnames(1)
	if e != nil && !errors.Is(e, io.EOF) {
		return nil, e
	}
	if len(names) != 0 {
		return nil, knowledge.ErrNotebookCollision
	}
	return info, nil
}
