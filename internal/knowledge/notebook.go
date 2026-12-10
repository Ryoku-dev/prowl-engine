package knowledge

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/neur0map/prowl/internal/boundedio"
)

const (
	notebookManifestName   = ".prowl-notebook.json"
	notebookGeneratedStart = "<!-- prowl:note:start -->"
	notebookGeneratedEnd   = "<!-- prowl:note:end -->"
	maxNotebookNotes       = 2048
)

// NotebookKind distinguishes expiring observations from explicitly retained notes.
// Neither kind is accepted project policy.
type NotebookKind string

const (
	NotebookAutomatic NotebookKind = "automatic"
	NotebookDurable   NotebookKind = "durable"
)

var (
	ErrNotebookConflict  = errors.New("notebook owned content changed")
	ErrNotebookCollision = errors.New("notebook destination is not owned or is occupied")
	ErrNotebookMoving    = errors.New("notebook relocation pending; retry Relocate")
	ErrNotebookRetired   = errors.New("notebook relocated; open its canonical destination")
)

// Notebook owns only the paths recorded in its private manifest, never an entire
// Markdown directory. Close must not race operations. Other operations serialize
// on the pinned directory flock, including across separately opened handles.
type Notebook struct {
	root       *os.Root
	path       string
	repository *Repository
}

// NotebookNote supplies OKF metadata on creation and generated body content on
// updates. Durable updates preserve existing frontmatter byte-for-byte; edit that
// metadata in the canonical Markdown, not by resubmitting a reconstructed file.
type NotebookNote struct {
	Path     string
	Kind     NotebookKind
	Document *Document
}

// NotebookEntryInfo is manifest-owned metadata, not a claim that the canonical
// file still exists or passes ownership/content validation. Read verifies that.
type NotebookEntryInfo struct {
	Path string
	Kind NotebookKind
	ID   string
}

type notebookEntry struct {
	Kind NotebookKind `json:"kind"`
	ID   string       `json:"id"`
	Hash string       `json:"hash"`
}

type notebookMutation struct {
	Path   string         `json:"path"`
	Before string         `json:"before"`
	After  string         `json:"after"`
	Entry  *notebookEntry `json:"entry,omitempty"`
}

type notebookManifest struct {
	Version  int                      `json:"version"`
	ID       string                   `json:"id"`
	Notes    map[string]notebookEntry `json:"notes"`
	Pending  *notebookMutation        `json:"pending,omitempty"`
	Transfer *notebookTransfer        `json:"transfer,omitempty"`
	Retired  string                   `json:"retired,omitempty"`
}

// OpenNotebook explicitly claims or opens an absolute, caller-owned root. codec
// should be the existing okfv01.Codec. No-create never creates directories/files.
// A create may claim an existing directory but never existing Markdown files.
func OpenNotebook(ctx context.Context, root string, codec Codec, create bool) (*Notebook, error) {
	if codec == nil {
		return nil, errors.New("notebook requires an OKF codec")
	}
	pinned, err := notebookOpenAbsolute(ctx, root, create)
	if err != nil {
		return nil, err
	}
	n := &Notebook{root: pinned, path: filepath.Clean(root), repository: NewPinnedRepository(pinned, codec)}
	unlock, err := lockRootDirectory(ctx, pinned)
	if err != nil {
		pinned.Close()
		return nil, err
	}
	defer unlock()
	_, err = n.load(ctx)
	if os.IsNotExist(err) && create {
		var id [16]byte
		if _, err = rand.Read(id[:]); err == nil {
			err = pinned.Chmod(".", 0700)
		}
		if err == nil {
			err = n.saveNew(ctx, &notebookManifest{Version: 1, ID: hex.EncodeToString(id[:]), Notes: map[string]notebookEntry{}})
		}
	}
	if err != nil {
		pinned.Close()
		return nil, err
	}
	return n, nil
}

func (n *Notebook) Root() string { return n.path }
func (n *Notebook) Close() error { return n.root.Close() }

// notebookOpenAbsolute pins every component separately and rejects even in-root
// symbolic links. Only explicitly requested directories are created, never scans.
func notebookOpenAbsolute(ctx context.Context, path string, create bool) (*os.Root, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || path == string(filepath.Separator) {
		return nil, fmt.Errorf("notebook requires a clean absolute non-root path: %q", path)
	}
	root, err := os.OpenRoot(string(filepath.Separator))
	if err != nil {
		return nil, err
	}
	for _, part := range strings.Split(strings.TrimPrefix(path, string(filepath.Separator)), string(filepath.Separator)) {
		if part == ".obsidian" {
			root.Close()
			return nil, errors.New(".obsidian is not a notebook destination")
		}
		next, err := notebookChild(ctx, root, part, create)
		root.Close()
		if err != nil {
			return nil, err
		}
		root = next
	}
	return root, nil
}

func notebookChild(ctx context.Context, root *os.Root, name string, create bool) (*os.Root, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	info, err := root.Lstat(name)
	if os.IsNotExist(err) && create {
		if err = root.Mkdir(name, 0700); err != nil && !os.IsExist(err) {
			return nil, err
		}
		directory, syncErr := root.Open(".")
		if syncErr != nil {
			return nil, syncErr
		}
		syncErr = syncDirectoryAfterRename(directory)
		directory.Close()
		if syncErr != nil {
			return nil, syncErr
		}
		info, err = root.Lstat(name)
	}
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("unsafe notebook directory %q", name)
	}
	next, err := root.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	after, err := next.Stat(".")
	if err != nil || !os.SameFile(info, after) {
		next.Close()
		return nil, boundedio.ErrChangedIdentity
	}
	return next, nil
}

func notebookPath(path string) error {
	if path == "" || len(path) > 1024 || strings.ContainsAny(path, "\\\x00\r\n") || filepath.IsAbs(path) || filepath.ToSlash(filepath.Clean(path)) != path || !strings.HasSuffix(path, ".md") {
		return fmt.Errorf("unsafe notebook note path %q", path)
	}
	parts := strings.Split(path, "/")
	if len(parts) > 16 {
		return errors.New("notebook path is too deep")
	}
	for _, part := range parts {
		if part == "" || strings.HasPrefix(part, ".") || strings.TrimSpace(part) != part {
			return fmt.Errorf("unsafe notebook path component %q", part)
		}
	}
	return nil
}

func notebookParent(ctx context.Context, root *os.Root, path string, create bool) (*os.Root, string, error) {
	current, err := root.OpenRoot(".")
	if err != nil {
		return nil, "", err
	}
	parts := strings.Split(path, "/")
	for _, part := range parts[:len(parts)-1] {
		next, err := notebookChild(ctx, current, part, create)
		current.Close()
		if err != nil {
			return nil, "", err
		}
		current = next
		if create {
			if err := current.Chmod(".", 0700); err != nil {
				current.Close()
				return nil, "", err
			}
		}
	}
	return current, parts[len(parts)-1], nil
}

func notebookRead(ctx context.Context, root *os.Root, path string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	file, err := boundedio.OpenRegularNoFollow(root, filepath.FromSlash(path))
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return boundedio.ReadAllContext(ctx, file, MaxDocumentBytes)
}

func notebookWrite(ctx context.Context, root *os.Root, path string, data []byte) error {
	if int64(len(data)) > MaxDocumentBytes {
		return boundedio.ErrTooLarge
	}
	parent, base, err := notebookParent(ctx, root, path, true)
	if err != nil {
		return err
	}
	defer parent.Close()
	if err := ctx.Err(); err != nil {
		return err
	}
	if info, err := parent.Lstat(base); err == nil {
		if !info.Mode().IsRegular() {
			return ErrNotebookCollision
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	return atomicWriteInRoot(parent, base, data, 0600)
}

func notebookRemove(ctx context.Context, root *os.Root, path string) error {
	parent, base, err := notebookParent(ctx, root, path, false)
	if err != nil {
		return err
	}
	defer parent.Close()
	if err := ctx.Err(); err != nil {
		return err
	}
	info, err := parent.Lstat(base)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return ErrNotebookCollision
	}
	if err := parent.Remove(base); err != nil {
		return err
	}
	dir, err := parent.Open(".")
	if err != nil {
		return err
	}
	defer dir.Close()
	return syncDirectoryAfterRename(dir)
}

func notebookHash(data []byte) string {
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:])
}

func (n *Notebook) load(ctx context.Context) (*notebookManifest, error) {
	data, err := notebookRead(ctx, n.root, notebookManifestName)
	if err != nil {
		return nil, err
	}
	var m notebookManifest
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	if m.Version != 1 || len(m.ID) != 32 || m.Notes == nil || len(m.Notes) > maxNotebookNotes {
		return nil, errors.New("invalid or unsupported notebook manifest")
	}
	for path, entry := range m.Notes {
		if err := notebookPath(path); err != nil {
			return nil, err
		}
		if !notebookEntryValid(entry) {
			return nil, errors.New("invalid notebook ownership entry")
		}
	}
	if m.Pending != nil {
		p := m.Pending
		if err := notebookPath(p.Path); err != nil {
			return nil, err
		}
		if (p.Entry != nil && !notebookEntryValid(*p.Entry)) || (p.Entry == nil && p.After != "") {
			return nil, errors.New("invalid notebook mutation")
		}
		if (p.Before != "" && len(p.Before) != 64) || (p.Entry != nil && len(p.After) != 64) || (p.Entry == nil && p.Before == "") {
			return nil, errors.New("invalid notebook mutation hashes")
		}
	}
	if m.Transfer != nil {
		if err := m.Transfer.validate(); err != nil {
			return nil, err
		}
		if m.Pending != nil || m.Transfer.ID != m.ID || len(m.Transfer.Files) != len(m.Notes) {
			return nil, errors.New("inconsistent notebook transfer ownership")
		}
		for path := range m.Notes {
			if _, ok := m.Transfer.Files[path]; !ok {
				return nil, errors.New("incomplete notebook transfer journal")
			}
		}
	}
	return &m, ctx.Err()
}

func notebookEntryValid(e notebookEntry) bool {
	return (e.Kind == NotebookAutomatic || e.Kind == NotebookDurable) && len(e.Hash) == 64 && len(e.ID) <= 1024
}

func (n *Notebook) save(ctx context.Context, m *notebookManifest) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return notebookWrite(ctx, n.root, notebookManifestName, data)
}

// recoverMutation handles either side of an interrupted note/manifest commit.
// It never repairs ambiguous human edits by overwriting their content.
func (n *Notebook) recoverMutation(ctx context.Context, m *notebookManifest) error {
	if m.Pending == nil {
		return nil
	}
	p := m.Pending
	data, err := notebookRead(ctx, n.root, p.Path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	hash := ""
	if err == nil {
		hash = notebookHash(data)
	}
	if hash == p.After {
		if p.Entry == nil {
			delete(m.Notes, p.Path)
		} else {
			m.Notes[p.Path] = *p.Entry
		}
	} else if hash != p.Before {
		return fmt.Errorf("%w: interrupted mutation of %s", ErrNotebookConflict, p.Path)
	}
	m.Pending = nil
	return n.save(ctx, m)
}

func (n *Notebook) begin(ctx context.Context) (*notebookManifest, func(), error) {
	unlock, err := lockRootDirectory(ctx, n.root)
	if err != nil {
		return nil, nil, err
	}
	m, err := n.load(ctx)
	if err == nil {
		err = n.checkBinding(ctx)
	}
	if err == nil && m.Retired != "" {
		err = fmt.Errorf("%w: %s", ErrNotebookRetired, m.Retired)
	}
	if err == nil && m.Transfer != nil {
		err = ErrNotebookMoving
	}
	if err == nil {
		err = n.recoverMutation(ctx, m)
	}
	if err != nil {
		unlock()
		return nil, nil, err
	}
	return m, unlock, nil
}

func (n *Notebook) owned(ctx context.Context, m *notebookManifest, path string) (*Document, []byte, notebookEntry, error) {
	if err := notebookPath(path); err != nil {
		return nil, nil, notebookEntry{}, err
	}
	entry, ok := m.Notes[path]
	if !ok {
		return nil, nil, entry, fmt.Errorf("%w: %s", ErrNotebookCollision, path)
	}
	data, err := notebookRead(ctx, n.root, path)
	if err != nil {
		return nil, nil, entry, err
	}
	doc, err := n.repository.Codec.Parse(path, data)
	if err != nil {
		return nil, data, entry, err
	}
	if doc.Prowl.Source != string(entry.Kind) || doc.Prowl.ID != entry.ID || notebookPolicy(doc) {
		return nil, nil, entry, fmt.Errorf("%w: ownership metadata of %s", ErrNotebookConflict, path)
	}
	return doc, data, entry, ctx.Err()
}

func notebookPolicy(doc *Document) bool {
	return strings.EqualFold(doc.Prowl.Status, "accepted") || strings.EqualFold(doc.Prowl.Status, "approved")
}

// Read returns a manifest-owned note, including human annotations. A changed
// automatic body can be read/exported, but cannot be overwritten or forgotten.
func (n *Notebook) Read(ctx context.Context, path string) (*Document, error) {
	m, unlock, err := n.begin(ctx)
	if err != nil {
		return nil, err
	}
	defer unlock()
	doc, _, _, err := n.owned(ctx, m, path)
	return doc, err
}

// ReadSnapshot returns the parsed document and its exact canonical bytes from
// one owned read under the notebook lock. Unlike Read, it rejects edits to owned
// generated content: the whole file for automatic notes, or only the generated
// block for durable notes. Durable human frontmatter and outside annotations are
// returned unchanged. No document or bytes are returned on a conflict.
func (n *Notebook) ReadSnapshot(ctx context.Context, path string) (*Document, []byte, error) {
	m, unlock, err := n.begin(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer unlock()
	doc, data, entry, readErr := n.owned(ctx, m, path)
	if data == nil {
		return nil, nil, readErr
	}
	protected := data
	if entry.Kind == NotebookDurable {
		start, end, err := notebookBlock(data)
		if err != nil {
			return nil, nil, fmt.Errorf("%w: generated block of %s", ErrNotebookConflict, path)
		}
		protected = data[start:end]
	}
	if notebookHash(protected) != entry.Hash {
		return nil, nil, fmt.Errorf("%w: generated content of %s", ErrNotebookConflict, path)
	}
	if readErr != nil {
		return nil, nil, readErr
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	return doc, data, nil
}

// List reads exactly the manifest paths; it never traverses unrelated Markdown.
func (n *Notebook) List(ctx context.Context) ([]*Document, error) {
	m, unlock, err := n.begin(ctx)
	if err != nil {
		return nil, err
	}
	defer unlock()
	paths := notebookPaths(m)
	docs := make([]*Document, 0, len(paths))
	for _, path := range paths {
		doc, _, _, err := n.owned(ctx, m, path)
		if err != nil {
			return nil, err
		}
		docs = append(docs, doc)
	}
	return docs, nil
}

// Entries returns sorted manifest-owned metadata without opening any note body
// or traversing the notebook. The manifest's existing 2048-entry bound applies.
// It intentionally does not reconcile a pending note mutation, which would read
// its body: callers receive the last committed ownership snapshot and must Read
// each selected path before consuming it. Files can change after enumeration.
func (n *Notebook) Entries(ctx context.Context) ([]NotebookEntryInfo, error) {
	unlock, err := lockRootDirectory(ctx, n.root)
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
	if m.Retired != "" {
		return nil, fmt.Errorf("%w: %s", ErrNotebookRetired, m.Retired)
	}
	if m.Transfer != nil {
		return nil, ErrNotebookMoving
	}
	entries := make([]NotebookEntryInfo, 0, len(m.Notes))
	for path, entry := range m.Notes {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		entries = append(entries, NotebookEntryInfo{Path: path, Kind: entry.Kind, ID: entry.ID})
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Path < entries[j].Path })
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return entries, nil
}

func notebookPaths(m *notebookManifest) []string {
	paths := make([]string, 0, len(m.Notes))
	for path := range m.Notes {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	return paths
}

func notebookBlock(data []byte) (int, int, error) {
	start := bytes.Index(data, []byte(notebookGeneratedStart))
	end := bytes.Index(data, []byte(notebookGeneratedEnd))
	if start < 0 || end < start || bytes.Count(data, []byte(notebookGeneratedStart)) != 1 || bytes.Count(data, []byte(notebookGeneratedEnd)) != 1 {
		return 0, 0, ErrNotebookConflict
	}
	return start, end + len(notebookGeneratedEnd), nil
}

// Upsert refuses an occupied unowned path. Automatic notes are whole-document
// generated; durable notes own only a delimited block. Human edits to that block
// are conflicts, while all bytes outside it survive durable updates unchanged.
func (n *Notebook) Upsert(ctx context.Context, note NotebookNote) (*Document, error) {
	if note.Document != nil && int64(len(note.Document.Body)) > MaxDocumentBytes {
		return nil, boundedio.ErrTooLarge
	}
	if err := notebookPath(note.Path); err != nil {
		return nil, err
	}
	if note.Document == nil || (note.Kind != NotebookAutomatic && note.Kind != NotebookDurable) {
		return nil, errors.New("note requires a document and explicit kind")
	}
	if notebookPolicy(note.Document) || (note.Document.Prowl.Source != "" && note.Document.Prowl.Source != string(note.Kind)) {
		return nil, errors.New("accepted policy and foreign sources are not notebook notes")
	}
	if bytes.Contains(note.Document.Body, []byte(notebookGeneratedStart)) || bytes.Contains(note.Document.Body, []byte(notebookGeneratedEnd)) {
		return nil, errors.New("generated body contains reserved notebook markers")
	}
	m, unlock, err := n.begin(ctx)
	if err != nil {
		return nil, err
	}
	defer unlock()
	input := *note.Document
	input.Path = note.Path
	input.Prowl.Source = string(note.Kind)
	var before []byte
	var data []byte
	var entry notebookEntry
	if existing, ok := m.Notes[note.Path]; ok {
		_, previous, _, err := n.owned(ctx, m, note.Path)
		if err != nil {
			return nil, err
		}
		before = previous
		if existing.Kind != note.Kind || existing.ID != input.Prowl.ID {
			return nil, ErrNotebookConflict
		}
		if note.Kind == NotebookAutomatic {
			if notebookHash(before) != existing.Hash {
				return nil, ErrNotebookConflict
			}
		} else {
			start, end, err := notebookBlock(before)
			if err != nil || notebookHash(before[start:end]) != existing.Hash {
				return nil, ErrNotebookConflict
			}
			block := notebookMakeBlock(input.Body)
			data = make([]byte, 0, start+len(block)+len(before)-end)
			data = append(data, before[:start]...)
			data = append(data, block...)
			data = append(data, before[end:]...)
		}
	} else {
		if len(m.Notes) >= maxNotebookNotes {
			return nil, errors.New("notebook note limit reached")
		}
		if _, err := notebookRead(ctx, n.root, note.Path); !os.IsNotExist(err) {
			if err != nil {
				return nil, err
			}
			return nil, ErrNotebookCollision
		}
	}
	if data == nil {
		if note.Kind == NotebookDurable {
			input.Body = append(notebookMakeBlock(input.Body), '\n')
		}
		data, err = n.repository.Codec.Marshal(&input)
		if err != nil {
			return nil, err
		}
	}
	if int64(len(data)) > MaxDocumentBytes {
		return nil, boundedio.ErrTooLarge
	}
	parsed, err := n.repository.Codec.Parse(note.Path, data)
	if err != nil {
		return nil, err
	}
	entry = notebookEntry{Kind: note.Kind, ID: parsed.Prowl.ID, Hash: notebookHash(data)}
	if note.Kind == NotebookDurable {
		start, end, err := notebookBlock(data)
		if err != nil {
			return nil, err
		}
		entry.Hash = notebookHash(data[start:end])
	}
	if !notebookEntryValid(entry) {
		return nil, errors.New("invalid notebook ownership entry")
	}
	beforeHash := ""
	if before != nil {
		beforeHash = notebookHash(before)
	}
	m.Pending = &notebookMutation{Path: note.Path, Before: beforeHash, After: notebookHash(data), Entry: &entry}
	if err := n.save(ctx, m); err != nil {
		return nil, err
	}
	if err := notebookCheckHash(ctx, n.root, note.Path, beforeHash); err != nil {
		return nil, err
	}
	if before == nil {
		err = notebookCreate(ctx, n.root, note.Path, data)
	} else {
		err = notebookWrite(ctx, n.root, note.Path, data)
	}
	if err != nil {
		return nil, err
	}
	if err := n.recoverMutation(ctx, m); err != nil {
		return nil, err
	}
	return parsed, nil
}

func notebookMakeBlock(body []byte) []byte {
	block := make([]byte, 0, len(body)+len(notebookGeneratedStart)+len(notebookGeneratedEnd)+2)
	block = append(block, notebookGeneratedStart...)
	block = append(block, '\n')
	block = append(block, body...)
	if len(body) > 0 && body[len(body)-1] != '\n' {
		block = append(block, '\n')
	}
	return append(block, notebookGeneratedEnd...)
}

func notebookSelection(m *notebookManifest, paths []string) ([]string, error) {
	if len(paths) == 0 || len(paths) > maxNotebookNotes {
		return nil, errors.New("explicit nonempty notebook selection required")
	}
	selected := make([]string, 0, len(paths))
	seen := map[string]bool{}
	for _, path := range paths {
		if err := notebookPath(path); err != nil {
			return nil, err
		}
		if _, ok := m.Notes[path]; !ok {
			return nil, ErrNotebookCollision
		}
		if seen[path] {
			return nil, errors.New("duplicate notebook selection")
		}
		seen[path] = true
		selected = append(selected, path)
	}
	sort.Strings(selected)
	return selected, nil
}

// DeleteAutomatic forgets only explicitly selected, unchanged automatic notes.
// A cancellation can commit a prefix; retrying remaining selected paths is safe.
// Durable notes and accepted policy are never removed by this operation.
func (n *Notebook) DeleteAutomatic(ctx context.Context, paths []string) error {
	m, unlock, err := n.begin(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	selected, err := notebookSelection(m, paths)
	if err != nil {
		return err
	}
	for _, path := range selected {
		_, data, entry, err := n.owned(ctx, m, path)
		if err != nil {
			return err
		}
		if entry.Kind != NotebookAutomatic || notebookHash(data) != entry.Hash {
			return fmt.Errorf("%w: cannot forget %s", ErrNotebookConflict, path)
		}
	}
	for _, path := range selected {
		_, data, _, err := n.owned(ctx, m, path)
		if err != nil {
			return err
		}
		if notebookHash(data) != m.Notes[path].Hash {
			return ErrNotebookConflict
		}
		m.Pending = &notebookMutation{Path: path, Before: notebookHash(data)}
		if err := n.save(ctx, m); err != nil {
			return err
		}
		if err := notebookCheckHash(ctx, n.root, path, m.Pending.Before); err != nil {
			return err
		}
		if err := notebookRemove(ctx, n.root, path); err != nil {
			return err
		}
		if err := n.recoverMutation(ctx, m); err != nil {
			return err
		}
	}
	return nil
}

func notebookCheckHash(ctx context.Context, root *os.Root, path, expected string) error {
	data, err := notebookRead(ctx, root, path)
	if os.IsNotExist(err) && expected == "" {
		return nil
	}
	if err != nil {
		return err
	}
	if notebookHash(data) != expected {
		return ErrNotebookConflict
	}
	return nil
}

// notebookCreate publishes a fully fsynced regular file with an exclusive link,
// not a rename that could overwrite a concurrently introduced unrelated file.
func notebookCreate(ctx context.Context, root *os.Root, path string, data []byte) error {
	if int64(len(data)) > MaxDocumentBytes {
		return boundedio.ErrTooLarge
	}
	parent, base, err := notebookParent(ctx, root, path, true)
	if err != nil {
		return err
	}
	defer parent.Close()
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	stage := ".prowl-note-" + hex.EncodeToString(nonce[:])
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := atomicWriteInRoot(parent, stage, data, 0600); err != nil {
		return err
	}
	defer parent.Remove(stage)
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := parent.Link(stage, base); err != nil {
		if os.IsExist(err) {
			return ErrNotebookCollision
		}
		return err
	}
	dir, err := parent.Open(".")
	if err != nil {
		return err
	}
	defer dir.Close()
	return syncDirectoryAfterRename(dir)
}

func (n *Notebook) saveNew(ctx context.Context, m *notebookManifest) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return notebookCreate(ctx, n.root, notebookManifestName, data)
}
