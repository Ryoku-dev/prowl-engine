package remotegit

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"path"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/neur0map/prowl/internal/remotegit/object"
	"github.com/neur0map/prowl/internal/remotegit/pack"
)

func (r *Repository) list(ctx context.Context, request ListRequest, pattern string) (result ListResult, err error) {
	op := r.client.operation(ctx)
	defer op.cancel()
	result.Result = r.result([]string{request.Path})
	op.output = encodedSize(result) + 512
	defer func() { result.Cost = op.cost; resultError(&result.Result, err) }()
	if err = safePath(request.Path, true); err != nil {
		return result, err
	}
	if len(pattern) > op.limits.MaxQueryBytes {
		return result, &LimitError{Resource: "query"}
	}
	if pattern != "" {
		if _, err = path.Match(pattern, ""); err != nil {
			return result, err
		}
	}
	query := fingerprint([]any{request.Path, request.Recursive, pattern})
	state, err := r.client.decode(request.Next, "list", r.cursorPin(), query)
	if err != nil {
		return result, err
	}
	w, err := r.walker(op, request.Path, request.Recursive, state)
	if err != nil {
		return result, err
	}
	limit := pageLimit(request.Limit, op.limits.MaxFiles)
	for {
		entry, ok, nextErr := w.next()
		if nextErr != nil {
			err = nextErr
			if isLimit(err) {
				partial(&result.Result, "limit-files")
				r.nextToken(&result.Result, op, w.state, "list", query)
			}
			return result, err
		}
		if !ok {
			break
		}
		matches := true
		if pattern != "" {
			target := path.Base(entry.Path)
			if strings.Contains(pattern, "/") {
				target = entry.Path
			}
			matches, _ = path.Match(pattern, target)
		}
		if !matches {
			result.Coverage.Scanned++
			continue
		}
		if len(result.Entries) >= limit {
			w.retry(entry)
			partial(&result.Result, "limit-entries")
			r.nextToken(&result.Result, op, w.state, "list", query)
			break
		}
		if err = op.admit(encodedSize(entry)); err != nil {
			w.retry(entry)
			partial(&result.Result, "limit-output")
			r.nextToken(&result.Result, op, w.state, "list", query)
			err = nil
			break
		}
		result.Coverage.Scanned++
		result.Coverage.Matched++
		result.Entries = append(result.Entries, entry)
	}
	return result, nil
}
func (r *Repository) List(ctx context.Context, request ListRequest) (ListResult, error) {
	return r.list(ctx, request, "")
}

// Find uses Go path.Match glob syntax: a pattern without a slash matches each
// basename; a slash matches the complete repository-relative path. It is not grep.
func (r *Repository) Find(ctx context.Context, request FindRequest) (FindResult, error) {
	result, err := r.list(ctx, ListRequest{Path: request.Path, Recursive: true, Limit: request.Limit, Next: request.Next}, request.Pattern)
	return FindResult{Result: result.Result, Entries: result.Entries}, err
}
func pathsForRead(ctx context.Context, paths []string, limits Limits) ([]string, error) {
	seen := map[string]bool{}
	var unique []string
	total := 0
	for _, p := range paths {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := safePath(p, false); err != nil {
			return nil, err
		}
		if seen[p] {
			continue
		}
		seen[p] = true
		if len(unique) >= limits.MaxFiles {
			return nil, &LimitError{Resource: "paths"}
		}
		total += len(p)
		if int64(total) > limits.MaxOutputBytes/4 {
			return nil, &LimitError{Resource: "query"}
		}
		unique = append(unique, p)
	}
	sort.Strings(unique)
	return unique, nil
}
func flagsFor(data []byte, kind string) []string {
	var flags []string
	if kind == "symlink" {
		flags = append(flags, "symlink-target-not-followed")
	}
	if bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
		flags = append(flags, "binary")
	}
	if bytes.HasPrefix(data, []byte("version https://git-lfs.github.com/spec/v1\n")) || bytes.HasPrefix(data, []byte("version https://git-lfs.github.com/spec/v1\r\n")) {
		flags = append(flags, "lfs-pointer-not-hydrated")
	}
	return flags
}
func sourceBlob(entry *Entry, data []byte) {
	sum := sha256.Sum256(data)
	entry.Source.SHA256 = hex.EncodeToString(sum[:])
}
func (r *Repository) blobs(op *operation, entries []Entry) (map[object.OID]pack.Raw, error) {
	if err := op.ctx.Err(); err != nil {
		return nil, err
	}
	found := map[object.OID]pack.Raw{}
	var missing []object.OID
	seen := map[object.OID]bool{}
	for _, entry := range entries {
		oid, err := object.ParseOID(entry.OID)
		if err != nil {
			return nil, err
		}
		if seen[oid] {
			continue
		}
		seen[oid] = true
		typ, data, cached, err := r.client.cache.get(oid, op.limits.MaxObjectBytes)
		if err != nil {
			return nil, err
		}
		if cached {
			if typ != object.Blob {
				return nil, ErrProtocol
			}
			if err = op.chargeObject(oid, len(data)); err != nil {
				return nil, err
			}
			found[oid] = pack.Raw{OID: oid, Type: typ, Data: data}
		} else {
			missing = append(missing, oid)
		}
	}
	if len(missing) > 0 {
		fetched, err := r.client.fetch(op, missing, false)
		if err != nil {
			return nil, err
		}
		for _, oid := range missing {
			raw := fetched[oid]
			if raw.Type != object.Blob {
				return nil, ErrProtocol
			}
			found[oid] = raw
		}
	}
	for _, raw := range found {
		op.cost.Blobs++
		op.cost.BlobBytes += int64(len(raw.Data))
	}
	return found, nil
}
func adaptiveBatch(average int64) int {
	if average == 0 {
		return 1
	}
	if average <= 32<<10 {
		return 8
	}
	if average <= 256<<10 {
		return 4
	}
	if average <= 1<<20 {
		return 2
	}
	return 1
}
func (r *Repository) ReadBatch(ctx context.Context, request ReadBatchRequest) (result ReadBatchResult, err error) {
	op := r.client.operation(ctx)
	defer op.cancel()
	result.Result = r.result(nil)
	defer func() { result.Cost = op.cost; resultError(&result.Result, err) }()
	paths, err := pathsForRead(op.ctx, request.Paths, op.limits)
	if err != nil {
		return result, err
	}
	result.Coverage.Scope = paths
	op.output = encodedSize(result) + 512
	query := fingerprint(paths)
	state, err := r.client.decode(request.Next, "read", r.cursorPin(), query)
	if err != nil {
		return result, err
	}
	if state.Index > len(paths) {
		return result, ErrContinuation
	}
	var average int64
	for state.Index < len(paths) {
		start := state.Index
		end := start + adaptiveBatch(average)
		if end > len(paths) {
			end = len(paths)
		}
		var entries []Entry
		for _, p := range paths[start:end] {
			member, e := r.lookup(op, p)
			if e != nil {
				err = e
				r.nextToken(&result.Result, op, state, "read", query)
				return result, err
			}
			entries = append(entries, r.entry(p, member))
		}
		var readable []Entry
		for _, entry := range entries {
			if entry.Kind == "file" || entry.Kind == "symlink" {
				readable = append(readable, entry)
			}
		}
		blobs, e := r.blobs(op, readable)
		if e != nil {
			err = e
			r.nextToken(&result.Result, op, state, "read", query)
			return result, err
		}
		var total int64
		for _, entry := range entries {
			if entry.Kind != "file" && entry.Kind != "symlink" {
				skip(&result.Result, entry.Kind)
				result.Coverage.Scanned++
				state.Index++
				continue
			}
			oid, _ := object.ParseOID(entry.OID)
			data := blobs[oid].Data
			total += int64(len(data))
			sourceBlob(&entry, data)
			blob := Blob{Entry: entry, Data: data, Bytes: int64(len(data)), Flags: flagsFor(data, entry.Kind)}
			// []byte JSON is base64. Count it without allocating an encoded copy.
			size := encodedSize(Blob{Entry: entry, Bytes: blob.Bytes, Flags: blob.Flags}) - 2 + int64(base64.StdEncoding.EncodedLen(len(data)))
			if e = op.admit(size); e != nil {
				partial(&result.Result, "limit-output")
				r.nextToken(&result.Result, op, state, "read", query)
				return result, nil
			}
			result.Blobs = append(result.Blobs, blob)
			result.Coverage.Scanned++
			result.Coverage.Matched++
			state.Index++
		}
		if len(readable) > 0 {
			average = total / int64(len(readable))
		}
	}
	return result, nil
}

// Search fetches complete blobs and searches locally. No claim is made that Git
// supports remote grep, or that skipped binary/LFS/link content was searched.
func (r *Repository) Search(ctx context.Context, request SearchRequest) (result SearchResult, err error) {
	op := r.client.operation(ctx)
	defer op.cancel()
	result.Result = r.result([]string{request.Path})
	op.output = encodedSize(result) + 512
	defer func() { result.Cost = op.cost; resultError(&result.Result, err) }()
	if request.Query == "" {
		return result, errors.New("search query must not be empty")
	}
	if len(request.Query) > op.limits.MaxQueryBytes {
		return result, &LimitError{Resource: "query"}
	}
	if err = safePath(request.Path, true); err != nil {
		return result, err
	}
	pattern := request.Query
	if !request.Regex {
		pattern = regexp.QuoteMeta(pattern)
	}
	if request.IgnoreCase {
		pattern = "(?i)" + pattern
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return result, err
	}
	query := fingerprint([]any{request.Path, request.Query, request.Regex, request.IgnoreCase})
	state, err := r.client.decode(request.Next, "search", r.cursorPin(), query)
	if err != nil {
		return result, err
	}
	w, err := r.walker(op, request.Path, true, state)
	if err != nil {
		return result, err
	}
	limit := pageLimit(request.Limit, op.limits.MaxMatches)
	var prepared []Entry
	var ready map[object.OID]pack.Raw
	var average int64
	for {
		var entry Entry
		var e error
		if len(prepared) > 0 {
			entry = prepared[0]
			prepared = prepared[1:]
			w.state.Pending = w.state.Pending[1:]
		} else {
			var ok bool
			entry, ok, e = w.next()
			if e != nil {
				err = e
				if isLimit(err) {
					r.nextToken(&result.Result, op, w.state, "search", query)
				}
				return result, err
			}
			if !ok {
				break
			}
			if entry.Kind == "tree" {
				continue
			}
			if entry.Kind != "file" {
				result.Coverage.Scanned++
				skip(&result.Result, entry.Kind)
				continue
			}
			candidates := []Entry{entry}
			for len(candidates) < adaptiveBatch(average) {
				next, ok, nextErr := w.next()
				// Leave a failing cursor intact; completed candidates can still be read,
				// and the failure will be reported when that cursor is reached again.
				if nextErr != nil || !ok {
					break
				}
				if next.Kind == "tree" {
					continue
				}
				if next.Kind != "file" {
					result.Coverage.Scanned++
					skip(&result.Result, next.Kind)
					continue
				}
				candidates = append(candidates, next)
			}
			prepared = candidates[1:]
			pending := make([]string, 0, len(prepared)+len(w.state.Pending))
			for _, next := range prepared {
				pending = append(pending, next.Path)
			}
			w.state.Pending = append(pending, w.state.Pending...)
			ready, e = r.blobs(op, candidates)
			if e != nil {
				w.retry(entry)
				r.nextToken(&result.Result, op, w.state, "search", query)
				return result, e
			}
			var size int64
			for _, raw := range ready {
				size += int64(len(raw.Data))
			}
			average = size / int64(len(ready))
		}
		oid, _ := object.ParseOID(entry.OID)
		data := ready[oid].Data
		flags := flagsFor(data, entry.Kind)
		if len(flags) > 0 {
			result.Coverage.Scanned++
			skip(&result.Result, flags[0])
			w.state.Line = 0
			continue
		}
		sourceBlob(&entry, data)
		line := 1
		offset := 0
		for offset < len(data) {
			rest := data[offset:]
			length := bytes.IndexByte(rest, '\n')
			if length < 0 {
				length = len(rest)
			}
			text := rest[:length]
			if line > w.state.Line && re.Match(text) {
				source := entry.Source
				source.StartLine = line
				source.EndLine = line
				match := Match{Path: entry.Path, OID: entry.OID, Line: line, Text: string(text), Source: source}
				if e = op.admit(encodedSize(match)); e != nil {
					w.retry(entry)
					w.state.Line = line - 1
					partial(&result.Result, "limit-output")
					r.nextToken(&result.Result, op, w.state, "search", query)
					return result, nil
				}
				result.Matches = append(result.Matches, match)
				result.Coverage.Matched++
				if len(result.Matches) >= limit {
					w.retry(entry)
					w.state.Line = line
					partial(&result.Result, "limit-matches")
					r.nextToken(&result.Result, op, w.state, "search", query)
					return result, nil
				}
			}
			offset += length + 1
			line++
			if e = op.ctx.Err(); e != nil {
				w.retry(entry)
				w.state.Line = line - 1
				r.nextToken(&result.Result, op, w.state, "search", query)
				return result, e
			}
		}
		w.state.Line = 0
		result.Coverage.Scanned++
	}
	return result, nil
}

func (r *Repository) Log(ctx context.Context, request LogRequest) (result LogResult, err error) {
	op := r.client.operation(ctx)
	defer op.cancel()
	result.Result = r.result([]string{r.snapshot.Commit})
	op.output = encodedSize(result) + 512
	defer func() { result.Cost = op.cost; resultError(&result.Result, err) }()
	state, err := r.client.decode(request.Next, "log", r.cursorPin(), "")
	if err != nil {
		return result, err
	}
	if !state.Started {
		state.Started = true
		state.Frontier = []string{r.snapshot.Commit}
	}
	seen := map[string]bool{}
	for _, oid := range state.Seen {
		seen[oid] = true
	}
	limit := pageLimit(request.Limit, op.limits.MaxMatches)
	for len(state.Frontier) > 0 {
		oidString := state.Frontier[0]
		if seen[oidString] {
			state.Frontier = state.Frontier[1:]
			continue
		}
		if len(result.Commits) >= limit {
			partial(&result.Result, "limit-commits")
			r.nextToken(&result.Result, op, state, "log", "")
			break
		}
		oid, e := object.ParseOID(oidString)
		if e != nil {
			return result, ErrContinuation
		}
		data, e := r.object(op, oid, object.Commit)
		if e != nil {
			r.nextToken(&result.Result, op, state, "log", "")
			return result, e
		}
		parsed, e := object.ParseCommit(data)
		if e != nil {
			return result, e
		}
		commit := Commit{OID: oidString, Tree: parsed.Tree.String(), Author: parsed.Author, Time: parsed.Time, Message: parsed.Message, Source: r.source("", oidString)}
		for _, parent := range parsed.Parents {
			commit.Parents = append(commit.Parents, parent.String())
		}
		if e = op.admit(encodedSize(commit)); e != nil {
			partial(&result.Result, "limit-output")
			r.nextToken(&result.Result, op, state, "log", "")
			return result, nil
		}
		result.Commits = append(result.Commits, commit)
		result.Coverage.Scanned++
		result.Coverage.Matched++
		state.Frontier = state.Frontier[1:]
		state.Frontier = append(state.Frontier, commit.Parents...)
		seen[oidString] = true
		state.Seen = append(state.Seen, oidString)
		if len(state.Seen) > op.limits.MaxObjects || len(state.Frontier) > op.limits.MaxObjects {
			partial(&result.Result, "limit-history")
			r.nextToken(&result.Result, op, state, "log", "")
			return result, nil
		}
	}
	return result, nil
}
