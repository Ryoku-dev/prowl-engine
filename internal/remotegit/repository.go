package remotegit

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/neur0map/prowl/internal/evidence"
	"github.com/neur0map/prowl/internal/remotegit/object"
	"github.com/neur0map/prowl/internal/remotegit/pack"
	"github.com/neur0map/prowl/internal/remotegit/pktline"
)

func safeRef(s string) bool {
	if s == "" || len(s) > 4096 || strings.ContainsAny(s, " \t\r\n\x00~^:?*[\\") || strings.Contains(s, "..") || strings.Contains(s, "@{") {
		return false
	}
	return !strings.HasPrefix(s, "-")
}
func safePath(p string, empty bool) error {
	if p == "" && empty {
		return nil
	}
	if p == "" || len(p) > 16384 || !utf8.ValidString(p) || !filepath.IsLocal(filepath.FromSlash(p)) || strings.HasPrefix(p, "/") || strings.Contains(p, "\\") || strings.ContainsRune(p, 0) {
		return ErrUnsafePath
	}
	for _, part := range strings.Split(p, "/") {
		if part == "" || part == "." || part == ".." || strings.EqualFold(strings.TrimRight(part, ". "), ".git") {
			return ErrUnsafePath
		}
		for _, c := range part {
			if c < 32 || c == 127 {
				return ErrUnsafePath
			}
		}
	}
	return nil
}
func (c *Client) rawRefs(op *operation, prefixes []string) ([]Ref, error) {
	for _, prefix := range prefixes {
		if prefix != "" && !safeRef(prefix) {
			return nil, ErrUnsafePath
		}
	}
	s, err := c.session(op)
	if err != nil {
		return nil, err
	}
	defer s.close()
	args := []string{"peel", "symrefs"}
	for _, prefix := range prefixes {
		if prefix != "" {
			args = append(args, "ref-prefix "+prefix)
		}
	}
	if err = s.command("ls-refs", args); err != nil {
		return nil, err
	}
	var refs []Ref
	for {
		kind, p, err := s.pr.ReadPkt()
		if err != nil {
			return nil, err
		}
		if kind == pktline.Flush {
			break
		}
		if kind != pktline.Data {
			return nil, ErrProtocol
		}
		fields := strings.Fields(string(p))
		if len(fields) < 2 {
			return nil, ErrProtocol
		}
		if fields[0] == "unborn" {
			continue
		}
		oid, err := object.ParseOID(fields[0])
		if err != nil || oid.IsZero() || !safeRef(fields[1]) {
			return nil, ErrProtocol
		}
		ref := Ref{Name: fields[1], OID: oid.String()}
		for _, field := range fields[2:] {
			if value, ok := strings.CutPrefix(field, "peeled:"); ok {
				oid, err := object.ParseOID(value)
				if err != nil || oid.IsZero() {
					return nil, ErrProtocol
				}
				ref.Peeled = oid.String()
			}
			if value, ok := strings.CutPrefix(field, "symref-target:"); ok {
				if !safeRef(value) {
					return nil, ErrProtocol
				}
				ref.Symbolic = value
			}
		}
		inScope := len(prefixes) == 0
		for _, prefix := range prefixes {
			if strings.HasPrefix(ref.Name, prefix) {
				inScope = true
				break
			}
		}
		if !inScope {
			continue
		}
		if len(refs) >= op.limits.MaxFiles {
			return nil, &LimitError{Resource: "refs"}
		}
		refs = append(refs, ref)
	}
	if err := s.finish(); err != nil {
		return nil, err
	}
	sort.Slice(refs, func(i, j int) bool { return refs[i].Name < refs[j].Name })
	for i := 1; i < len(refs); i++ {
		if refs[i-1].Name == refs[i].Name {
			return nil, ErrProtocol
		}
	}
	return refs, nil
}

func (c *Client) Open(ctx context.Context, request OpenRequest) (repo *Repository, result OpenResult, err error) {
	op := c.operation(ctx)
	defer op.cancel()
	result.Coverage = evidence.Coverage{Complete: true, Scope: []string{request.Ref}}
	result.Source = evidence.Source{Kind: "git", URI: c.canonical, Trust: "external"}
	result.Snapshot = Snapshot{Repository: c.canonical, RequestedRef: request.Ref}
	defer func() { result.Cost = op.cost; resultError(&result.Result, err) }()
	ref := request.Ref
	if ref == "" {
		ref = "HEAD"
	}
	if !safeRef(ref) {
		return nil, result, ErrUnsafePath
	}
	var oid object.OID
	if object.IsHex(ref) && len(ref) == 64 {
		return nil, result, &UnsupportedError{Feature: "object-format", Value: "sha256"}
	}
	if object.IsHex(ref) && len(ref) == 40 {
		oid, err = object.ParseOID(ref)
		if err != nil {
			return nil, result, err
		}
	} else {
		names := []string{ref}
		if !strings.HasPrefix(ref, "refs/") && ref != "HEAD" {
			names = append(names, "refs/heads/"+ref, "refs/tags/"+ref)
		}
		refs, e := c.rawRefs(op, names)
		if e != nil {
			return nil, result, e
		}
		var selected *Ref
		for _, name := range names {
			for i := range refs {
				if refs[i].Name == name {
					if selected != nil && selected.OID != refs[i].OID {
						return nil, result, errors.New("ambiguous ref; use its full refs/ name")
					}
					selected = &refs[i]
				}
			}
		}
		if selected == nil {
			return nil, result, ErrNotFound
		}
		value := selected.OID
		if selected.Peeled != "" {
			value = selected.Peeled
		}
		oid, err = object.ParseOID(value)
		if err != nil {
			return nil, result, err
		}
	}
	// Always ask this repository for the selected commit, even on cache hits.
	// A globally known SHA is not evidence of this repository's membership/access.
	raw, err := c.fetch(op, []object.OID{oid}, true)
	if err != nil {
		return nil, result, err
	}
	current := raw[oid]
	for depth := 0; current.Type == object.Tag; depth++ {
		if depth >= 32 {
			return nil, result, &LimitError{Resource: "tag-depth"}
		}
		next, _, e := object.ParseTag(current.Data)
		if e != nil {
			return nil, result, e
		}
		raw, e = c.fetch(op, []object.OID{next}, true)
		if e != nil {
			return nil, result, e
		}
		oid = next
		current = raw[oid]
	}
	if current.Type != object.Commit {
		return nil, result, errors.New("requested ref is not a commit")
	}
	commit, err := object.ParseCommit(current.Data)
	if err != nil {
		return nil, result, err
	}
	repo = &Repository{client: c, commit: oid, tree: commit.Tree, snapshot: Snapshot{Repository: c.canonical, RequestedRef: ref, Commit: oid.String(), RootTree: commit.Tree.String()}}
	result.Result = repo.result([]string{ref})
	result.Coverage.Scanned = 1
	result.Coverage.Matched = 1
	return repo, result, nil
}

func (c *Client) fetch(op *operation, wants []object.OID, commit bool) (map[object.OID]pack.Raw, error) {
	// Explicit wants survive tree:0. Positive depths also admit descendants
	// and are rejected by hosts such as GitHub.
	const filter = "tree:0"
	if len(wants) == 0 {
		return map[object.OID]pack.Raw{}, nil
	}
	if len(wants) > 8 {
		return nil, &LimitError{Resource: "batch"}
	}
	if op.cost.Objects >= op.limits.MaxObjects {
		return nil, &LimitError{Resource: "objects"}
	}
	s, err := c.session(op)
	if err != nil {
		return nil, err
	}
	defer s.close()
	args := []string{"ofs-delta", "no-progress", "filter " + filter}
	if commit {
		args = append(args, "deepen 1")
	}
	seen := map[object.OID]bool{}
	for _, oid := range wants {
		if !seen[oid] {
			args = append(args, "want "+oid.String())
			seen[oid] = true
		}
	}
	args = append(args, "done")
	if err = s.command("fetch", args); err != nil {
		return nil, err
	}
	var wire bytes.Buffer
	section := ""
	havePack := false
	for {
		kind, p, err := s.pr.ReadPkt()
		if err != nil {
			return nil, err
		}
		if kind == pktline.Flush {
			break
		}
		if kind == pktline.Delim {
			if section == "packfile" {
				return nil, ErrProtocol
			}
			section = ""
			continue
		}
		if kind != pktline.Data {
			return nil, ErrProtocol
		}
		if section == "packfile" {
			if len(p) == 0 {
				return nil, ErrProtocol
			}
			switch p[0] {
			case 1:
				if _, err := wire.Write(p[1:]); err != nil {
					return nil, err
				}
			case 2: // Progress is deliberately discarded, but still charged by wireReader.
			case 3:
				return nil, fetchRejection(p[1:], filter)
			default:
				return nil, ErrProtocol
			}
			continue
		}
		line := strings.TrimSuffix(string(p), "\n")
		if strings.HasPrefix(line, "ERR ") {
			return nil, fetchRejection([]byte(line), filter)
		}
		if section == "" {
			switch line {
			case "packfile":
				if havePack {
					return nil, ErrProtocol
				}
				havePack = true
				section = line
			case "shallow-info", "acknowledgments":
				section = line
			case "packfile-uris":
				return nil, &UnsupportedError{Feature: "packfile-uris", Value: "external pack retrieval disabled"}
			default:
				return nil, ErrProtocol
			}
		} else if section == "shallow-info" {
			fields := strings.Fields(line)
			if len(fields) != 2 || (fields[0] != "shallow" && fields[0] != "unshallow") {
				return nil, ErrProtocol
			}
			if _, err := object.ParseOID(fields[1]); err != nil {
				return nil, ErrProtocol
			}
		} else if section == "acknowledgments" {
			if line != "NAK" && line != "ready" && !strings.HasPrefix(line, "ACK ") {
				return nil, ErrProtocol
			}
		}
	}
	if !havePack {
		return nil, ErrProtocol
	}
	if err = s.finish(); err != nil {
		return nil, err
	}
	staged := map[object.OID]pack.Raw{}
	var raws []pack.Raw
	remaining := uint64(op.limits.MaxObjects - op.cost.Objects)
	if remaining > uint64(^uint32(0)) {
		remaining = uint64(^uint32(0))
	}
	opt := pack.Options{Context: op.ctx, MaxObjects: uint32(remaining), MaxObjectSize: op.limits.MaxObjectBytes, MaxTotalBytes: op.limits.MaxDecompressedBytes - op.cost.DecompressedBytes, MaxInflatedBytes: op.limits.MaxDecompressedBytes, UsedBytes: &op.cost.DecompressedBytes}
	if opt.MaxTotalBytes <= 0 {
		return nil, &LimitError{Resource: "decompressed"}
	}
	err = pack.Parse(bytes.NewReader(wire.Bytes()), opt, func(raw pack.Raw) error {
		op.cost.Objects++
		op.loaded[raw.OID] = true
		staged[raw.OID] = raw
		raws = append(raws, raw)
		return nil
	})
	if errors.Is(err, pack.ErrLimit) {
		return nil, &LimitError{Resource: "pack"}
	}
	if err != nil {
		return nil, err
	}
	for _, oid := range wants {
		if _, ok := staged[oid]; !ok {
			return nil, fmt.Errorf("%w: requested object omitted", ErrProtocol)
		}
	}
	if err = c.cache.putBatch(op.ctx, raws); err != nil {
		return nil, err
	}
	return staged, nil
}
func (r *Repository) object(op *operation, oid object.OID, typ object.Type) ([]byte, error) {
	if err := op.ctx.Err(); err != nil {
		return nil, err
	}
	t, data, found, err := r.client.cache.get(oid, op.limits.MaxObjectBytes)
	if err != nil {
		return nil, err
	}
	if found {
		if t != typ {
			return nil, ErrProtocol
		}
		if err = op.chargeObject(oid, len(data)); err != nil {
			return nil, err
		}
		return data, nil
	}
	raws, err := r.client.fetch(op, []object.OID{oid}, typ == object.Commit)
	if err != nil {
		return nil, err
	}
	raw := raws[oid]
	if raw.Type != typ {
		return nil, ErrProtocol
	}
	return raw.Data, nil
}
func (r *Repository) entries(op *operation, oid object.OID) ([]object.Entry, error) {
	if entries, ok := op.trees[oid]; ok {
		return entries, nil
	}
	data, err := r.object(op, oid, object.Tree)
	if err != nil {
		return nil, err
	}
	entries, err := object.ParseTree(data)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for _, entry := range entries {
		if err := safePath(entry.Name, false); err != nil || strings.Contains(entry.Name, "/") || seen[entry.Name] || entry.OID.IsZero() {
			return nil, ErrUnsafePath
		}
		seen[entry.Name] = true
		switch entry.Mode {
		case object.ModeDir, object.ModeFile, object.ModeExec, object.ModeSymlink, object.ModeGitlink:
		default:
			return nil, &UnsupportedError{Feature: "tree-mode", Value: fmt.Sprintf("%o", entry.Mode)}
		}
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name < entries[j].Name })
	op.trees[oid] = entries
	return entries, nil
}
func (r *Repository) lookup(op *operation, p string) (object.Entry, error) {
	if err := safePath(p, true); err != nil {
		return object.Entry{}, err
	}
	entry := object.Entry{Mode: object.ModeDir, OID: r.tree}
	if p == "" {
		return entry, nil
	}
	parts := strings.Split(p, "/")
	if len(parts) > op.limits.MaxDepth {
		return object.Entry{}, &LimitError{Resource: "depth"}
	}
	for _, part := range parts {
		if !entry.IsDir() {
			return object.Entry{}, ErrNotFound
		}
		entries, err := r.entries(op, entry.OID)
		if err != nil {
			return object.Entry{}, err
		}
		found := false
		for _, e := range entries {
			if e.Name == part {
				entry = e
				found = true
				break
			}
		}
		if !found {
			return object.Entry{}, ErrNotFound
		}
	}
	return entry, nil
}
func (r *Repository) entry(p string, e object.Entry) Entry {
	kind := "file"
	if e.IsDir() {
		kind = "tree"
	}
	if e.IsSymlink() {
		kind = "symlink"
	}
	if e.IsGitlink() {
		kind = "gitlink"
	}
	return Entry{Path: p, OID: e.OID.String(), Mode: e.Mode, Kind: kind, Source: r.source(p, r.snapshot.Commit)}
}
func encodedSize(v any) int64 { b, _ := json.Marshal(v); return int64(len(b)) + 1 }
func pageLimit(want, max int) int {
	if want <= 0 || want > max {
		return max
	}
	return want
}

// Read returns one complete blob, not a server-side byte-range fetch.
func (r *Repository) Read(ctx context.Context, path string) (ReadBatchResult, error) {
	return r.ReadBatch(ctx, ReadBatchRequest{Paths: []string{path}})
}

// Refs is live metadata. Continuations are tied to the complete advertised ref
// identity so a moving branch cannot silently shift pages.
func (c *Client) Refs(ctx context.Context, request RefsRequest) (result RefsResult, err error) {
	op := c.operation(ctx)
	defer op.cancel()
	result.Coverage = evidence.Coverage{Complete: true, Scope: []string{request.Prefix}}
	result.Source = evidence.Source{Kind: "git", URI: c.canonical, Trust: "external"}
	op.output = encodedSize(result) + 512
	defer func() { result.Cost = op.cost; resultError(&result.Result, err) }()
	refs, err := c.rawRefs(op, []string{request.Prefix})
	if err != nil {
		return result, err
	}
	identity := fingerprint(refs)
	result.Source.SHA256 = identity
	result.Snapshot.Repository = c.canonical
	state, err := c.decode(request.Next, "refs", identity, request.Prefix)
	if err != nil {
		return result, err
	}
	limit := pageLimit(request.Limit, op.limits.MaxFiles)
	index := state.Index
	if index < 0 || index > len(refs) {
		return result, ErrContinuation
	}
	for index < len(refs) && len(result.Refs) < limit {
		if err = op.admit(encodedSize(refs[index])); err != nil {
			partial(&result.Result, "limit-output")
			err = nil
			break
		}
		result.Refs = append(result.Refs, refs[index])
		index++
		result.Coverage.Scanned++
		result.Coverage.Matched++
	}
	if index < len(refs) {
		partial(&result.Result, "limit-refs")
		state.Index = index
		token := c.encode(state, "refs", identity, request.Prefix)
		if token != "" && op.admit(int64(len(token))) == nil {
			result.Coverage.Next = token
		} else {
			partial(&result.Result, "continuation-limit")
		}
	}
	return result, nil
}

func fetchRejection(message []byte, filter string) error {
	lower := strings.ToLower(string(message))
	if strings.Contains(lower, "filter") {
		return &UnsupportedError{Feature: "filter", Value: filter}
	}
	return errors.New("remote rejected Git fetch")
}
