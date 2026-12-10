package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/neur0map/prowl/internal/application"
	"github.com/neur0map/prowl/internal/assist"
	"github.com/neur0map/prowl/internal/config"
	contextpacket "github.com/neur0map/prowl/internal/context"
	"github.com/neur0map/prowl/internal/embed"
	"github.com/neur0map/prowl/internal/index"
	"github.com/neur0map/prowl/internal/knowledge"
	"github.com/neur0map/prowl/internal/knowledge/okfv01"
	"github.com/neur0map/prowl/internal/parse/extract"
	"github.com/neur0map/prowl/internal/query"
	"github.com/neur0map/prowl/internal/review"
	"github.com/neur0map/prowl/internal/store"
	"github.com/neur0map/prowl/internal/wip"
	"github.com/neur0map/prowl/internal/workspace"
)

// runEphemeral keeps the code index in memory. The
// caller must already be inside the desired filesystem sandbox.
func runEphemeral(ctx context.Context, req request) (response, error) {
	switch req.Operation {
	case "find", "definition", "references", "search", "context", "outline", "callers", "callees", "impact", "entrypoints", "tests", "overview", "status", "changed", "wip", "knowledge-list", "knowledge-show", "knowledge-lint", "knowledge-propose", "knowledge-proposals", "knowledge-proposal-show", "knowledge-decide", "review-plan", "review-unit", "review-check", "review-cleanup":
	default:
		return response{}, errors.New("operation requires persistent code intelligence state")
	}
	if (req.Operation != "references" && (req.ReferenceOffset != 0 || req.ReferenceCursor != "" || req.ReferenceGeneration != "" ||
		req.ReferenceLimit != 0 || req.RustCfg != nil || req.CargoFeatures != nil ||
		req.CargoPackageFeatures != nil || req.EphemeralCursorKey != "")) || (req.Review != nil && req.Operation != "review-plan") || (len(req.Report) != 0 && req.Operation != "review-check") || (req.ReviewStateKey != "" && !strings.HasPrefix(req.Operation, "review-")) ||
		(req.Proposal != nil && req.Operation != "knowledge-propose") || (req.Decision != nil && req.Operation != "knowledge-decide") {
		return response{}, errors.New("options require a supported operation with persistent code intelligence state")
	}
	if !filepath.IsAbs(req.Root) {
		return response{}, errors.New("an absolute project root is required")
	}
	info, err := os.Stat(req.Root)
	if err != nil {
		return response{}, err
	}
	if !info.IsDir() {
		return response{}, errors.New("project root is not a directory")
	}
	if req.Operation == "review-unit" || req.Operation == "review-check" {
		return ephemeralReviewRead(ctx, req, info)
	}
	if req.Operation == "review-cleanup" {
		if err := clearEphemeralReviewState(req.ReviewStateKey); err != nil {
			return response{}, err
		}
		return response{Result: json.RawMessage(`{"cleared":true}`)}, nil
	}
	if req.Operation == "knowledge-lint" {
		return ephemeralKnowledgeLint(ctx, req, info)
	}
	if req.Operation == "knowledge-list" || req.Operation == "knowledge-show" {
		return ephemeralKnowledge(ctx, req)
	}
	if req.Operation == "knowledge-propose" || req.Operation == "knowledge-proposals" || req.Operation == "knowledge-proposal-show" || req.Operation == "knowledge-decide" {
		return ephemeralKnowledgeReview(ctx, req)
	}
	db, err := store.OpenMemory()
	if err != nil {
		return response{}, err
	}
	defer db.Close()
	if err := db.SetMeta("ai_enabled", "true"); err != nil {
		return response{}, err
	}
	defaults := config.Default()
	options := index.Options{Ignore: defaults.Ignore, Languages: defaults.Languages}
	snapshot, err := index.SourceSnapshotWithOptionsContext(ctx, req.Root, options)
	if err != nil {
		return response{}, err
	}
	options.ExpectedRoot = snapshot.RootIdentity
	if _, err := index.IndexWithOptionsContext(ctx, db, req.Root, options); err != nil {
		return response{}, err
	}
	var inferencer assist.Inferencer
	if ephemeralNeedsVectors(req.Operation) {
		model, err := embed.Load()
		if err != nil {
			return response{}, err
		}
		composite := assist.Composite{Emb: model}
		inferencer = composite
		if _, err := index.BuildVectors(ctx, db, composite, composite.EmbedModelID(), index.VectorBudget{}, nil); err != nil {
			return response{}, fmt.Errorf("code potion indexing: %w", err)
		}
	}
	current, err := index.SourceSnapshotWithOptionsContext(ctx, req.Root, options)
	if err != nil {
		return response{}, err
	}
	if current.Signature != snapshot.Signature {
		return response{}, index.ErrSourcesChanged
	}
	if err := index.ValidateSnapshotWithExpectedContext(ctx, db, req.Root, options, snapshot.Paths); err != nil {
		return response{}, errors.Join(index.ErrSourcesChanged, err)
	}
	if strings.HasPrefix(req.Operation, "review-") {
		if err := db.SetMetaContext(ctx, "cli_sig", strconv.FormatUint(current.Signature, 16)); err != nil {
			return response{}, err
		}
	}
	if req.Operation == "references" {
		key, err := hex.DecodeString(req.EphemeralCursorKey)
		if err != nil || len(key) != 32 {
			return response{}, errors.New("references require a caller-managed 32-byte ephemeral cursor key")
		}
		version := index.Version()
		if strings.HasPrefix(version, "process-") {
			return response{}, errors.New("ephemeral pagination requires a stable worker build identity")
		}
		identity := sha256.Sum256([]byte(fmt.Sprintf("hyakki-ephemeral-v1\x00%s\x00%s\x00%d", filepath.Clean(req.Root), version, snapshot.Signature)))
		if err := db.SetMeta("reference_generation", hex.EncodeToString(identity[:])); err != nil {
			return response{}, err
		}
		if err := db.SetMeta("reference_cursor_key", hex.EncodeToString(key)); err != nil {
			return response{}, err
		}
	}
	var localDocs []*knowledge.Document
	var localRoot *os.Root
	if req.Operation == "context" {
		localRoot, err = os.OpenRoot(req.Root)
		if err != nil {
			return response{}, err
		}
		defer localRoot.Close()
		rootInfo, err := localRoot.Stat(".")
		if err != nil {
			return response{}, err
		}
		if !os.SameFile(rootInfo, snapshot.RootIdentity) {
			return response{}, index.ErrSourcesChanged
		}
		localDocs, err = readProjectKnowledge(ctx, localRoot)
		if err != nil {
			return response{}, err
		}
	}
	project := &application.Project{
		Workspace: &workspace.Workspace{Root: req.Root},
		Store:     db,
		Query:     query.NewWithAssist(db, inferencer).WithRootIdentity(snapshot.RootIdentity),
		Context: &contextpacket.Service{
			ProjectLocalKnowledge: localDocs,
			ProjectLocalRoot:      localRoot,
			Store:                 db,
			Root:                  req.Root,
			Reranker:              contextpacket.AssistSemanticReranker{Inferencer: inferencer},
		},
	}
	if strings.HasPrefix(req.Operation, "review-") {
		stateRoot, statePath, closeState, err := openEphemeralReviewState(req.ReviewStateKey)
		if err != nil {
			return response{}, fmt.Errorf("sandbox review state unavailable: %w", err)
		}
		defer closeState()
		refresh := func(ctx context.Context) (string, error) {
			before, err := index.SourceSnapshotWithOptionsContext(ctx, req.Root, options)
			if err != nil {
				return "", err
			}
			if _, err := index.IndexWithOptionsContext(ctx, db, req.Root, options); err != nil {
				return "", err
			}
			after, err := index.SourceSnapshotWithOptionsContext(ctx, req.Root, options)
			if err != nil {
				_ = db.SetMeta("index_state", "incomplete")
				return "", err
			}
			if before.Signature != after.Signature {
				_ = db.SetMeta("index_state", "incomplete")
				return "", index.ErrSourcesChanged
			}
			if err := index.ValidateSnapshotWithExpectedContext(ctx, db, req.Root, options, before.Paths); err != nil {
				_ = db.SetMeta("index_state", "incomplete")
				return "", errors.Join(index.ErrSourcesChanged, err)
			}
			sig := strconv.FormatUint(after.Signature, 16)
			if err := db.SetMetaContext(ctx, "cli_sig", sig); err != nil {
				_ = db.SetMeta("index_state", "incomplete")
				return "", err
			}
			return sig, nil
		}
		workspaceHandle, err := os.Open(req.Root)
		if err != nil {
			return response{}, err
		}
		defer workspaceHandle.Close()
		workspaceInfo, err := workspaceHandle.Stat()
		if err != nil {
			return response{}, err
		}
		if !os.SameFile(workspaceInfo, snapshot.RootIdentity) {
			return response{}, index.ErrSourcesChanged
		}
		project.Review = review.NewService(review.ServiceOptions{Root: req.Root, ExpectedRoot: snapshot.RootIdentity, WorkspacePath: statePath, ReviewStateRoot: statePath, ReviewStateRootHandle: stateRoot, Config: defaults, Store: db, Query: project.Query, Context: project.Context, Git: review.ExecGit{WorkspaceRoot: req.Root, WorkspaceHandle: workspaceHandle}, Refresh: refresh})
	}
	if req.Operation == "changed" || req.Operation == "wip" {
		var value any
		if req.Operation == "changed" {
			value, err = changedFilesAt(ctx, project, snapshot.RootIdentity)
		} else {
			var sizes map[string]int64
			sizes, err = db.FileSizes()
			if err == nil {
				indexed := make(map[string]bool, len(sizes))
				for path := range sizes {
					indexed[path] = true
				}
				value, err = wip.Investigate(ctx, req.Root, indexed, project.Query, wip.Options{ExpectedRoot: snapshot.RootIdentity})
			}
		}
		if err != nil {
			return response{}, err
		}
		result, err := json.Marshal(value)
		if err != nil {
			return response{}, err
		}
		stats, err := db.MeasureAnswer(value)
		if err != nil {
			return response{}, err
		}
		return response{Result: result, Measurement: stats}, nil
	}
	return queryProject(ctx, project, req)
}

func ephemeralNeedsVectors(operation string) bool {
	return operation == "search" || operation == "context" || operation == "status"
}

func ephemeralKnowledge(ctx context.Context, req request) (response, error) {
	root, err := os.OpenRoot(req.Root)
	if err != nil {
		return response{}, err
	}
	defer root.Close()
	docs, err := readProjectKnowledge(ctx, root)
	if err != nil {
		return response{}, err
	}
	type entry struct {
		ID           string             `json:"id"`
		Path         string             `json:"path"`
		PathSelector string             `json:"path_selector"`
		Type         string             `json:"type"`
		Title        string             `json:"title"`
		Description  string             `json:"description,omitempty"`
		Body         string             `json:"body,omitempty"`
		Freshness    string             `json:"freshness"`
		Anchors      []knowledge.Anchor `json:"anchors,omitempty"`
	}
	items := []entry{}
	for _, doc := range docs {
		id := doc.Prowl.ID
		if id == "" {
			id = strings.TrimSuffix(filepath.ToSlash(doc.Path), filepath.Ext(doc.Path))
		}
		path := filepath.ToSlash(doc.Path)
		if req.Operation == "knowledge-show" {
			if selected, explicit := strings.CutPrefix(req.Query, "path:"); explicit {
				if selected != path {
					continue
				}
			} else if req.Query != id && req.Query != path {
				continue
			}
		}
		item := entry{ID: id, Path: doc.Path, PathSelector: "path:" + path, Type: doc.Type, Title: doc.Title, Description: doc.Description, Freshness: "unverified"}
		if req.Operation == "knowledge-show" {
			item.Body = string(doc.Body)
			item.Anchors = doc.Prowl.Anchors
		}
		items = append(items, item)
	}
	if req.Operation == "knowledge-show" && len(items) != 1 {
		return response{}, errors.New("project-local knowledge document not found or ambiguous; use path_selector from knowledge-list")
	}
	result, err := json.Marshal(map[string]any{"scope": "project-local-only", "documents": items})
	return response{Result: result}, err
}

func readProjectKnowledge(ctx context.Context, root *os.Root) ([]*knowledge.Document, error) {
	bundle, err := root.OpenRoot(filepath.Join(".prowl", "knowledge"))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer bundle.Close()
	repo := knowledge.NewRepository("", okfv01.Codec{})
	return repo.ListContextBoundedRoot(ctx, bundle, knowledge.ListLimits{Documents: 1000, Entries: knowledge.MaxListEntries})
}

func ephemeralKnowledgeReview(ctx context.Context, req request) (response, error) {
	workspace, err := os.OpenRoot(req.Root)
	if err != nil {
		return response{}, err
	}
	defer workspace.Close()
	bundlePath, inboxPath := filepath.Join(".prowl", "knowledge"), filepath.Join(".prowl", "proposals")
	if req.Operation == "knowledge-propose" {
		if runtime.GOOS == "windows" {
			return response{}, errors.New("project-local knowledge proposals are unavailable on Windows")
		}
		if req.Proposal == nil || req.Proposal.Target == "" || req.Proposal.Candidate == "" || len(req.Proposal.Candidate) > 48*1024 {
			return response{}, errors.New("a target and a candidate of at most 48 KiB are required")
		}
		if err := workspace.MkdirAll(bundlePath, 0700); err != nil {
			return response{}, err
		}
		if err := workspace.MkdirAll(inboxPath, 0700); err != nil {
			return response{}, err
		}
	}
	root, err := workspace.OpenRoot(inboxPath)
	if os.IsNotExist(err) && req.Operation == "knowledge-proposals" {
		result, e := json.Marshal(map[string]any{"scope": "project-local-only", "proposals": []any{}})
		return response{Result: result}, e
	}
	if err != nil {
		return response{}, err
	}
	defer root.Close()
	bundle, err := workspace.OpenRoot(bundlePath)
	if err != nil {
		return response{}, err
	}
	defer bundle.Close()
	repo := knowledge.NewPinnedRepository(bundle, okfv01.Codec{})
	inbox, err := knowledge.NewPinnedProjectReviewInbox(root, repo, workspace, inboxPath, bundlePath)
	if err != nil {
		return response{}, err
	}
	var value any
	switch req.Operation {
	case "knowledge-propose":
		proposal, _, e := inbox.ProposeDataContext(ctx, []byte(req.Proposal.Candidate), req.Proposal.Target, "hyakki", workspace, nil, time.Now())
		if e != nil {
			return response{}, e
		}
		state, e := inbox.DescribeContext(ctx, proposal.ID)
		if e != nil {
			return response{}, e
		}
		value = map[string]any{"scope": "project-local-only", "proposal": state.Proposal, "version": state.Version, "diff": state.Diff}
	case "knowledge-proposals":
		proposals, e := inbox.ListContext(ctx)
		if e != nil {
			return response{}, e
		}
		value = map[string]any{"scope": "project-local-only", "proposals": proposals}
	case "knowledge-proposal-show":
		state, e := inbox.DescribeContext(ctx, req.Query)
		if e != nil {
			return response{}, e
		}
		value = map[string]any{"scope": "project-local-only", "proposal": state.Proposal, "version": state.Version, "diff": state.Diff}
	case "knowledge-decide":
		if req.Decision == nil {
			return response{}, errors.New("proposal decision is required")
		}
		decision, e := inbox.Decide(ctx, knowledge.DecisionRequest{ProposalID: req.Decision.ID, Action: knowledge.DecisionAction(req.Decision.Action), ExpectedVersion: req.Decision.Version, IdempotencyKey: req.Decision.IdempotencyKey, PrincipalID: knowledge.LocalPrincipalID}, time.Now())
		if e != nil {
			return response{}, e
		}
		value = map[string]any{"scope": "project-local-only", "proposal": decision.Proposal, "version": decision.Version, "idempotent": decision.Idempotent}
	}
	result, err := json.Marshal(value)
	return response{Result: result}, err
}

func ephemeralKnowledgeLint(ctx context.Context, req request, expected os.FileInfo) (response, error) {
	workspace, err := os.OpenRoot(req.Root)
	if err != nil {
		return response{}, err
	}
	defer workspace.Close()
	actual, err := workspace.Stat(".")
	if err != nil {
		return response{}, err
	}
	if !os.SameFile(actual, expected) {
		return response{}, index.ErrSourcesChanged
	}
	bundle, err := workspace.OpenRoot(filepath.Join(".prowl", "knowledge"))
	if os.IsNotExist(err) {
		return response{Result: json.RawMessage(`[]`)}, nil
	}
	if err != nil {
		return response{}, err
	}
	defer bundle.Close()
	findings, err := knowledge.NewPinnedRepository(bundle, okfv01.Codec{}).LintPinned(ctx, workspace, extract.SymbolRange, knowledge.ListLimits{Documents: 1000, Entries: knowledge.MaxListEntries})
	if err != nil {
		return response{}, err
	}
	type entry struct {
		Source string `json:"source"`
		knowledge.Finding
	}
	result := make([]entry, 0, len(findings))
	for _, finding := range findings {
		finding.Message = strings.ReplaceAll(finding.Message, "run `prowl knowledge lint --repair` to update the anchor", "the anchor can be updated after review")
		result = append(result, entry{Source: "project-local", Finding: finding})
	}
	data, err := json.Marshal(result)
	return response{Result: data}, err
}
