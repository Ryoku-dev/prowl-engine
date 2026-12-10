// Package artifact retains redacted tool output in a project-scoped, expiring
// search projection. It never executes the commands that produced that output.
package artifact

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/neur0map/prowl/internal/learning"
	"github.com/neur0map/prowl/internal/redact"
	"github.com/neur0map/prowl/internal/store"
	"github.com/neur0map/prowl/internal/workspace"
)

const MaxInputBytes = 8 << 20

type Engine struct {
	Store       *store.Store
	Root        string
	Now         func() time.Time
	Retention   time.Duration
	MaxItems    int
	MaxBytes    int
	ownerScopes []string
}
type View struct {
	Artifact   store.OutputArtifact `json:"artifact"`
	Text       string               `json:"text"`
	Offset     int                  `json:"offset"`
	NextOffset int                  `json:"next_offset,omitempty"`
	Complete   bool                 `json:"complete"`
	Fidelity   string               `json:"fidelity"`
	Recovery   string               `json:"recovery"`
}

// ForWorkspace binds retained output to a resolved managed worktree. The store
// must be the workspace's resolved index (or the embedded host's explicit store).
// Historical scopes authorize only aliases supplied by that workspace; a handle
// never supplies its own owner.
func ForWorkspace(ctx context.Context, database *store.Store, ws *workspace.Workspace) (*Engine, error) {
	if ws == nil || !hexPart(ws.ProjectID, 32) || !hexPart(ws.WorktreeID, 32) {
		return nil, errors.New("output artifacts require a managed project and worktree identity")
	}
	engine := &Engine{Store: database, Root: ws.Root, ownerScopes: make([]string, 1, len(ws.LegacyScopes)+1)}
	engine.ownerScopes[0] = "v1/" + ws.ProjectID + "/" + ws.WorktreeID
	for _, scope := range ws.LegacyScopes {
		if !hexPart(scope, 32) {
			return nil, errors.New("invalid legacy output scope")
		}
		if !slices.Contains(engine.ownerScopes, scope) {
			engine.ownerScopes = append(engine.ownerScopes, scope)
		}
	}
	if err := engine.validate(); err != nil {
		return nil, err
	}
	if err := database.BindArtifactOwner(ctx, engine.scope()); err != nil {
		return nil, err
	}
	return engine, nil
}

func hexPart(value string, length int) bool {
	if len(value) != length {
		return false
	}
	for _, c := range value {
		if c < '0' || (c > '9' && c < 'a') || c > 'f' {
			return false
		}
	}
	return true
}

func (engine *Engine) now() time.Time {
	if engine.Now != nil {
		return engine.Now()
	}
	return time.Now()
}
func (engine *Engine) scope() string {
	if len(engine.ownerScopes) != 0 {
		return engine.ownerScopes[0]
	}
	return learning.Scope(engine.Root)
}

func (engine *Engine) scopes() []string {
	if len(engine.ownerScopes) != 0 {
		return engine.ownerScopes
	}
	return []string{engine.scope()}
}
func (engine *Engine) validate() error {
	if engine.Store == nil || engine.Root == "" {
		return errors.New("output artifacts require a store and project root")
	}
	return nil
}
func (engine *Engine) handleScope(id string) (string, bool) {
	if !strings.HasPrefix(id, "output:") {
		return "", false
	}
	end := strings.LastIndexByte(id, ':')
	if end < len("output:") || !hexPart(id[end+1:], 64) {
		return "", false
	}
	scope := id[len("output:"):end]
	if scope == engine.scope() || slices.Contains(engine.ownerScopes, scope) {
		return scope, true
	}
	return "", false
}

func (engine *Engine) Ingest(ctx context.Context, title string, reader io.Reader) (View, error) {
	if err := engine.validate(); err != nil {
		return View{}, err
	}
	if len(title) > 512 || !utf8.ValidString(title) || strings.ContainsAny(title, "\x00\r\n") {
		return View{}, errors.New("output title must be one UTF-8 line of at most 512 bytes")
	}
	data, err := io.ReadAll(io.LimitReader(reader, MaxInputBytes+1))
	if err != nil {
		return View{}, err
	}
	if len(data) > MaxInputBytes {
		return View{}, errors.New("output exceeds 8 MiB; split it before ingesting")
	}
	if !utf8.Valid(data) {
		return View{}, errors.New("output artifacts accept UTF-8 text, not binary data")
	}
	body, count := redact.Text(string(data))
	title, titleCount := redact.Text(title)
	count += titleCount
	if title == "" {
		title = "tool output"
	}
	scope := engine.scope()
	sum := sha256.Sum256([]byte(scope + "\x00" + title + "\x00" + body))
	id := "output:" + scope + ":" + hex.EncodeToString(sum[:])
	retention := engine.Retention
	if retention == 0 {
		retention = 7 * 24 * time.Hour
	}
	if retention < time.Minute || retention > 365*24*time.Hour {
		return View{}, errors.New("output retention must be 1 minute to 365 days")
	}
	maxItems := engine.MaxItems
	if maxItems == 0 {
		maxItems = 1000
	}
	maxBytes := engine.MaxBytes
	if maxBytes == 0 {
		maxBytes = 64 << 20
	}
	if maxItems < 1 || maxItems > 10000 || maxBytes < 1 || maxBytes > 1<<30 {
		return View{}, errors.New("invalid output retention limits")
	}
	now := engine.now()
	generation, err := engine.Store.GetMeta("reference_generation")
	if err != nil {
		return View{}, err
	}
	lines := strings.Count(body, "\n")
	if body != "" && !strings.HasSuffix(body, "\n") {
		lines++
	}
	record := store.OutputArtifact{ID: id, Scope: scope, Title: title, Body: body, Bytes: len(body), Lines: lines, Redactions: count, Generation: generation, CreatedAt: now.UnixNano(), ExpiresAt: now.Add(retention).UnixNano()}
	if err := engine.Store.PutArtifactScopes(ctx, engine.scopes(), record, maxItems, maxBytes); err != nil {
		return View{}, err
	}
	return engine.Get(ctx, id, 0, 1024)
}

func (engine *Engine) Get(ctx context.Context, id string, offset, bytes int) (View, error) {
	if err := engine.validate(); err != nil {
		return View{}, err
	}
	scope, valid := engine.handleScope(id)
	if !valid {
		return View{}, errors.New("output handle is malformed or belongs to another project")
	}
	if bytes == 0 {
		bytes = 4096
	}
	if bytes < 1 || bytes > 65536 || offset < 0 {
		return View{}, errors.New("output window requires a nonnegative offset and 1 to 65536 bytes")
	}
	record, err := engine.Store.GetArtifact(ctx, scope, id, engine.now().UnixNano())
	if err != nil {
		return View{}, err
	}
	if offset > len(record.Body) || offset < len(record.Body) && !utf8.RuneStart(record.Body[offset]) {
		return View{}, errors.New("output offset is out of range or splits UTF-8")
	}
	end := min(len(record.Body), offset+bytes)
	for end > offset && end < len(record.Body) && !utf8.RuneStart(record.Body[end]) {
		end--
	}
	if end == offset && offset < len(record.Body) {
		return View{}, errors.New("output window is too small for the next UTF-8 character")
	}
	view := View{Artifact: record, Text: record.Body[offset:end], Offset: offset, Complete: end == len(record.Body), Fidelity: "exact retained text", Recovery: fmt.Sprintf("prowl artifacts get %s --offset %d --bytes 4096", id, end)}
	if record.Redactions > 0 {
		view.Fidelity = "secret-shaped strings redacted; not byte-identical to input"
	}
	if !view.Complete {
		view.NextOffset = end
	} else {
		view.Recovery = ""
	}
	view.Artifact.Body = ""
	return view, nil
}

func (engine *Engine) Search(ctx context.Context, question string, limit int) ([]View, error) {
	if err := engine.validate(); err != nil {
		return nil, err
	}
	if len(question) > 8192 {
		return nil, errors.New("output question exceeds 8192 bytes")
	}
	if limit == 0 {
		limit = 5
	}
	if limit < 1 || limit > 50 {
		return nil, errors.New("output search limit must be 1 to 50")
	}
	records, err := engine.Store.SearchArtifactScopes(ctx, engine.scopes(), question, engine.now().UnixNano(), limit)
	if err != nil {
		return nil, err
	}
	out := make([]View, 0, len(records))
	for _, record := range records {
		snippet := record.Body
		if len(snippet) > 512 {
			end := 512
			for end > 0 && !utf8.RuneStart(snippet[end]) {
				end--
			}
			snippet = snippet[:end] + " ..."
		}
		record.Body = ""
		out = append(out, View{Artifact: record, Text: snippet, Fidelity: "search excerpt", Recovery: "prowl artifacts get " + record.ID + " --offset 0 --bytes 4096"})
	}
	return out, nil
}

func (engine *Engine) Prune(ctx context.Context, all bool) (int64, error) {
	if err := engine.validate(); err != nil {
		return 0, err
	}
	return engine.Store.PruneArtifactScopes(ctx, engine.scopes(), engine.now().UnixNano(), all)
}
