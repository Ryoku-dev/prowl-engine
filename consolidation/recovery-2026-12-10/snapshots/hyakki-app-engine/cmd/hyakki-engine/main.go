package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/neur0map/prowl/internal/application"
	"github.com/neur0map/prowl/internal/config"
	contextpacket "github.com/neur0map/prowl/internal/context"
	"github.com/neur0map/prowl/internal/doctor"
	"github.com/neur0map/prowl/internal/knowledge"
	"github.com/neur0map/prowl/internal/parse/extract"
	"github.com/neur0map/prowl/internal/query"
	"github.com/neur0map/prowl/internal/review"
	"github.com/neur0map/prowl/internal/rootcwd"
	"github.com/neur0map/prowl/internal/store"
	"github.com/neur0map/prowl/internal/wip"
)

type request struct {
	Root                 string              `json:"root"`
	State                string              `json:"state"`
	Operation            string              `json:"operation"`
	Query                string              `json:"query"`
	ReferenceOffset      int                 `json:"reference_offset,omitempty"`
	ReferenceCursor      string              `json:"reference_cursor,omitempty"`
	ReferenceGeneration  string              `json:"reference_generation,omitempty"`
	ReferenceLimit       int                 `json:"reference_limit,omitempty"`
	ReviewStateKey       string              `json:"review_state_key,omitempty"`
	EphemeralCursorKey   string              `json:"ephemeral_cursor_key,omitempty"`
	RustCfg              *[]string           `json:"rust_cfg,omitempty"`
	CargoFeatures        *[]string           `json:"cargo_features,omitempty"`
	CargoPackageFeatures map[string][]string `json:"cargo_package_features,omitempty"`
	Proposal             *proposalInput      `json:"proposal,omitempty"`
	Decision             *decisionInput      `json:"decision,omitempty"`
	Report               json.RawMessage     `json:"report,omitempty"`
	Review               *reviewInput        `json:"review,omitempty"`
}

type reviewInput struct {
	Commit string `json:"commit,omitempty"`
	Base   string `json:"base,omitempty"`
	Head   string `json:"head,omitempty"`
}

type proposalInput struct {
	Target    string `json:"target"`
	Candidate string `json:"candidate"`
}

type decisionInput struct {
	ID             string `json:"id"`
	Action         string `json:"action"`
	Version        string `json:"version"`
	IdempotencyKey string `json:"idempotency_key"`
}

type response struct {
	Result      json.RawMessage `json:"result"`
	Measurement store.Stats     `json:"measurement"`
}

type workerResponse struct {
	Result      json.RawMessage `json:"result,omitempty"`
	Measurement store.Stats     `json:"measurement"`
	Error       string          `json:"error,omitempty"`
	ErrorCode   string          `json:"error_code,omitempty"`
}

func serve(ctx context.Context, input io.Reader, output io.Writer) error {
	w := newWorker()
	defer w.close()
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 4096), (16<<20)+(64<<10))
	encoder := json.NewEncoder(output)
	for scanner.Scan() {
		var req request
		var answer workerResponse
		if err := json.NewDecoder(bytes.NewReader(scanner.Bytes())).Decode(&req); err != nil {
			answer.Error = "invalid request"
		} else if result, err := w.query(ctx, req); err != nil {
			if errors.Is(err, os.ErrPermission) {
				answer.Error = "access denied"
				answer.ErrorCode = "access_denied"
			} else {
				answer.Error = err.Error()
			}
		} else {
			answer.Result, answer.Measurement = result.Result, result.Measurement
		}
		if err := encoder.Encode(answer); err != nil {
			return err
		}
	}
	return scanner.Err()
}

type worker struct {
	projects map[string]*application.Project
	recent   []string
	// drain embeds the vector backlog left by a request's bounded pass while the
	// worker waits for the next request, which cancels it first.
	cancelDrain context.CancelFunc
	drained     chan struct{}
}

func (w *worker) stopDrain() {
	if w.cancelDrain == nil {
		return
	}
	w.cancelDrain()
	<-w.drained
	w.cancelDrain, w.drained = nil, nil
}

func (w *worker) startDrain(project *application.Project) {
	if project.Store.VectorsComplete() {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	w.cancelDrain, w.drained = cancel, done
	go func() {
		defer close(done)
		_, _ = project.BuildSemanticIndex(ctx, nil)
	}()
}

const maxOpenProjects = 2

var errChangedOutputLimit = errors.New("git output exceeds changed-files limit")

type changedOutput struct {
	buffer   bytes.Buffer
	limit    int
	exceeded bool
}

type changedDiagnostic struct{ buffer bytes.Buffer }

func (d *changedDiagnostic) Write(p []byte) (int, error) {
	remaining := 4096 - d.buffer.Len()
	if remaining > 0 {
		if remaining > len(p) {
			remaining = len(p)
		}
		_, _ = d.buffer.Write(p[:remaining])
	}
	return len(p), nil
}

func (b *changedOutput) Write(p []byte) (int, error) {
	if len(p) > b.limit-b.buffer.Len() {
		b.exceeded = true
		return 0, errChangedOutputLimit
	}
	return b.buffer.Write(p)
}

func runChangedGit(cmd *exec.Cmd, limit int) ([]byte, error) {
	output := &changedOutput{limit: limit}
	diagnostic := &changedDiagnostic{}
	cmd.Stdout = output
	cmd.Stderr = diagnostic
	err := cmd.Run()
	if output.exceeded {
		return nil, errChangedOutputLimit
	}
	if err != nil {
		if detail := strings.TrimSpace(strings.ToValidUTF8(diagnostic.buffer.String(), "�")); detail != "" {
			return nil, fmt.Errorf("%w: %s", err, detail)
		}
		return nil, err
	}
	return output.buffer.Bytes(), nil
}

func changedFiles(ctx context.Context, project *application.Project) (any, error) {
	return changedFilesAt(ctx, project, project.RootIdentity())
}

func changedFilesAt(ctx context.Context, project *application.Project, expected os.FileInfo) (any, error) {
	root := project.Workspace.Root
	rootFS, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	defer rootFS.Close()
	if expected != nil {
		info, err := rootFS.Stat(".")
		if err != nil || !os.SameFile(expected, info) {
			return nil, fmt.Errorf("project root changed; refresh the index")
		}
	}
	paths := map[string]bool{}
	base := "HEAD"
	head := exec.CommandContext(ctx, "git", "rev-parse", "--verify", "--quiet", "HEAD")
	closeHead, err := rootcwd.Bind(head, rootFS, root, expected != nil)
	if err != nil {
		return nil, err
	}
	_, err = runChangedGit(head, 4096)
	closeHead()
	if err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 1 {
			return nil, fmt.Errorf("cannot inspect workspace changes: %w", err)
		}
		base = "unborn"
	}
	argsList := [][]string{{"ls-files", "--others", "--exclude-standard", "-z", "--", "."}}
	if base == "HEAD" {
		argsList = append(argsList, []string{"diff", "--no-renames", "--relative", "--name-only", "-z", "HEAD", "--", "."})
	} else {
		argsList = append(argsList, []string{"diff", "--cached", "--no-renames", "--relative", "--name-only", "-z", "--", "."}, []string{"diff", "--no-renames", "--relative", "--name-only", "-z", "--", "."})
	}
	for _, args := range argsList {
		cmd := exec.CommandContext(ctx, "git", args...)
		closeDir, err := rootcwd.Bind(cmd, rootFS, root, expected != nil)
		if err != nil {
			return nil, err
		}
		out, err := runChangedGit(cmd, 64<<20)
		closeDir()
		if err != nil {
			return nil, fmt.Errorf("cannot inspect workspace changes: %w", err)
		}
		for _, name := range bytes.Split(out, []byte{0}) {
			if len(name) > 0 {
				paths[filepath.ToSlash(string(name))] = true
			}
		}
	}
	if len(paths) > 10000 {
		return nil, fmt.Errorf("too many changed files to summarize")
	}
	sizes, err := project.Store.FileSizes()
	if err != nil {
		return nil, err
	}
	type changedFile struct {
		File        string `json:"file"`
		Indexed     bool   `json:"indexed"`
		Impact      any    `json:"impact,omitempty"`
		ImpactError string `json:"impact_error,omitempty"`
	}
	names := make([]string, 0, len(paths))
	for name := range paths {
		names = append(names, name)
	}
	sort.Strings(names)
	files := make([]changedFile, 0, len(names))
	for _, name := range names {
		_, indexed := sizes[name]
		file := changedFile{File: name, Indexed: indexed}
		if indexed {
			impact, err := project.Query.BlastSummarize(name)
			if err != nil {
				file.ImpactError = err.Error()
			} else {
				file.Impact = impact
			}
		}
		files = append(files, file)
	}
	return struct {
		Base  string        `json:"base"`
		Files []changedFile `json:"files"`
	}{base, files}, nil
}

func listKnowledge(ctx context.Context, project *application.Project, target string) (any, error) {
	target = strings.TrimPrefix(target, "concept:")
	type entry struct {
		ID          string             `json:"id"`
		QualifiedID string             `json:"qualified_id"`
		Source      string             `json:"source"`
		Path        string             `json:"path"`
		Type        string             `json:"type"`
		Title       string             `json:"title"`
		Description string             `json:"description,omitempty"`
		Body        string             `json:"body,omitempty"`
		Anchors     []knowledge.Anchor `json:"anchors,omitempty"`
	}
	result := []entry{}
	qualified := []entry{}
	repositories := append([]*knowledge.Repository{project.Knowledge}, project.Context.AdditionalKnowledge...)
	for index, repo := range repositories {
		docs, err := repo.ListContext(ctx, 1000)
		if err != nil {
			return nil, err
		}
		for _, doc := range docs {
			id := doc.Prowl.ID
			if id == "" {
				id = strings.TrimSuffix(filepath.ToSlash(doc.Path), filepath.Ext(doc.Path))
			}
			source := "hyakki"
			qualifiedID := "hyakki:" + id
			if index > 0 {
				source = "existing-project"
				id = fmt.Sprintf("external:%d:%s", index-1, id)
				qualifiedID = id
			}
			if target != "" && target != qualifiedID && target != id && target != filepath.ToSlash(doc.Path) {
				continue
			}
			item := entry{ID: id, QualifiedID: qualifiedID, Source: source, Path: doc.Path, Type: doc.Type, Title: doc.Title, Description: doc.Description}
			if target != "" {
				item.Body = string(doc.Body)
				item.Anchors = doc.Prowl.Anchors
			}
			result = append(result, item)
			if target != "" && target == qualifiedID {
				qualified = append(qualified, item)
			}
		}
	}
	if len(qualified) > 0 {
		result = qualified
	}
	if target != "" && len(result) == 0 {
		return nil, fmt.Errorf("knowledge document not found")
	}
	if target != "" && len(result) > 1 {
		return nil, fmt.Errorf("knowledge document is ambiguous; use its source-qualified ID")
	}
	return result, nil
}

func lintKnowledge(project *application.Project) (any, error) {
	type entry struct {
		Source string `json:"source"`
		knowledge.Finding
	}
	result := []entry{}
	repositories := append([]*knowledge.Repository{project.Knowledge}, project.Context.AdditionalKnowledge...)
	for index, repo := range repositories {
		findings, err := repo.Lint(project.Workspace.Root, extract.SymbolRange)
		if err != nil {
			return nil, err
		}
		source := "hyakki"
		if index > 0 {
			source = "existing-project"
		}
		for _, finding := range findings {
			finding.Message = strings.ReplaceAll(finding.Message, "run `prowl knowledge lint --repair` to update the anchor", "the anchor can be updated after review")
			result = append(result, entry{Source: source, Finding: finding})
		}
	}
	return result, nil
}

func reviewKnowledge(project *application.Project, target string) (any, error) {
	type entry struct {
		Source   string             `json:"source"`
		Proposal knowledge.Proposal `json:"proposal"`
		Version  string             `json:"version,omitempty"`
		Diff     string             `json:"diff,omitempty"`
	}
	result := []entry{}
	repositories := append([]*knowledge.Repository{project.Knowledge}, project.Context.AdditionalKnowledge...)
	for index, repo := range repositories {
		prefix, source := "", "hyakki"
		if index > 0 {
			prefix, source = fmt.Sprintf("external:%d:", index-1), "existing-project"
		}
		id := target
		if target != "" {
			if index == 0 && strings.HasPrefix(target, "external:") {
				continue
			}
			if index > 0 {
				if !strings.HasPrefix(target, prefix) {
					continue
				}
				id = strings.TrimPrefix(target, prefix)
			}
		}
		inboxPath := filepath.Join(filepath.Dir(repo.Root), "proposals")
		var inbox *knowledge.ReviewInbox
		var closePinned func()
		if index > 0 {
			var err error
			inbox, closePinned, err = pinnedProjectKnowledgeInbox(project, repo)
			if os.IsNotExist(err) {
				continue
			}
			if err != nil {
				return nil, err
			}
			defer closePinned()
		} else {
			info, err := os.Lstat(inboxPath)
			if os.IsNotExist(err) {
				continue
			}
			if err != nil {
				return nil, err
			}
			if !info.IsDir() {
				return nil, fmt.Errorf("knowledge proposal inbox is not a directory")
			}
			inbox = knowledge.NewReviewInbox(inboxPath, repo)
		}
		if target != "" {
			review, err := inbox.Describe(id)
			if err != nil {
				return nil, err
			}
			review.Proposal.ID = prefix + review.Proposal.ID
			return entry{Source: source, Proposal: review.Proposal, Version: review.Version, Diff: review.Diff}, nil
		}
		proposals, err := inbox.List()
		if err != nil {
			return nil, err
		}
		for _, proposal := range proposals {
			proposal.ID = prefix + proposal.ID
			result = append(result, entry{Source: source, Proposal: proposal})
		}
	}
	if target != "" {
		return nil, fmt.Errorf("knowledge proposal not found")
	}
	return result, nil
}

// pinnedProjectKnowledgeInbox confines project-local proposal reads to the
// selected workspace, including when paths are replaced during a request.
func pinnedProjectKnowledgeInbox(project *application.Project, repo *knowledge.Repository) (*knowledge.ReviewInbox, func(), error) {
	root := project.Workspace.Root
	if filepath.Clean(repo.Root) != filepath.Join(filepath.Clean(root), ".prowl", "knowledge") {
		return nil, nil, fmt.Errorf("project knowledge is outside the selected workspace")
	}
	domain, err := os.OpenRoot(root)
	if err != nil {
		return nil, nil, err
	}
	closeDomain := func() { _ = domain.Close() }
	if expected := project.RootIdentity(); expected != nil {
		info, err := domain.Stat(".")
		if err != nil || !os.SameFile(expected, info) {
			closeDomain()
			return nil, nil, fmt.Errorf("project root changed; refresh the index")
		}
	}
	for _, rel := range []string{filepath.Join(".prowl", "knowledge"), filepath.Join(".prowl", "proposals")} {
		info, err := domain.Lstat(rel)
		if err != nil {
			closeDomain()
			return nil, nil, err
		}
		if !info.IsDir() {
			closeDomain()
			return nil, nil, fmt.Errorf("project knowledge directory is invalid")
		}
	}
	bundle, err := domain.OpenRoot(filepath.Join(".prowl", "knowledge"))
	if err != nil {
		closeDomain()
		return nil, nil, err
	}
	inboxRoot, err := domain.OpenRoot(filepath.Join(".prowl", "proposals"))
	if err != nil {
		_ = bundle.Close()
		closeDomain()
		return nil, nil, err
	}
	pinnedRepo := knowledge.NewPinnedRepository(bundle, repo.Codec)
	inbox, err := knowledge.NewPinnedProjectReviewInbox(inboxRoot, pinnedRepo, domain, filepath.Join(".prowl", "proposals"), filepath.Join(".prowl", "knowledge"))
	if err != nil {
		_ = inboxRoot.Close()
		_ = bundle.Close()
		closeDomain()
		return nil, nil, err
	}
	return inbox, func() { _ = inboxRoot.Close(); _ = bundle.Close(); closeDomain() }, nil
}

func proposeKnowledge(project *application.Project, input *proposalInput) (any, error) {
	if input == nil || input.Target == "" || input.Candidate == "" || len(input.Candidate) > 48*1024 {
		return nil, fmt.Errorf("a target and a candidate of at most 48 KiB are required")
	}
	for _, dir := range []string{project.Workspace.Knowledge, project.Workspace.Proposals} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
		info, err := os.Lstat(dir)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			return nil, fmt.Errorf("managed knowledge directory is invalid")
		}
	}
	file, err := os.CreateTemp(project.Workspace.Path, ".knowledge-candidate-*")
	if err != nil {
		return nil, err
	}
	defer os.Remove(file.Name())
	if _, err := file.WriteString(input.Candidate); err != nil {
		_ = file.Close()
		return nil, err
	}
	if err := file.Close(); err != nil {
		return nil, err
	}
	inbox := knowledge.NewReviewInbox(project.Workspace.Proposals, project.Knowledge)
	proposal, _, err := inbox.Propose(file.Name(), input.Target, "hyakki", project.Workspace.Root, extract.SymbolRange, time.Now())
	if err != nil {
		return nil, err
	}
	review, err := inbox.Describe(proposal.ID)
	if err != nil {
		return nil, err
	}
	return struct {
		Source   string             `json:"source"`
		Proposal knowledge.Proposal `json:"proposal"`
		Version  string             `json:"version"`
		Diff     string             `json:"diff"`
	}{"hyakki", review.Proposal, review.Version, review.Diff}, nil
}

func decideKnowledge(ctx context.Context, project *application.Project, input *decisionInput) (any, error) {
	if input == nil {
		return nil, fmt.Errorf("managed proposal decision required")
	}
	if strings.HasPrefix(input.ID, "external:") {
		id, ok := strings.CutPrefix(input.ID, "external:0:")
		if !ok || id == "" || len(project.Context.AdditionalKnowledge) != 1 {
			return nil, fmt.Errorf("project proposal decision unavailable")
		}
		inbox, closePinned, err := pinnedProjectKnowledgeInbox(project, project.Context.AdditionalKnowledge[0])
		if err != nil {
			return nil, err
		}
		defer closePinned()
		result, err := inbox.Decide(ctx, knowledge.DecisionRequest{
			ProposalID: id, Action: knowledge.DecisionAction(input.Action), ExpectedVersion: input.Version,
			IdempotencyKey: input.IdempotencyKey, PrincipalID: knowledge.LocalPrincipalID,
		}, time.Now())
		if err != nil {
			return nil, err
		}
		result.Proposal.ID = "external:0:" + result.Proposal.ID
		return struct {
			Proposal   knowledge.Proposal `json:"proposal"`
			Version    string             `json:"version"`
			Idempotent bool               `json:"idempotent"`
		}{result.Proposal, result.Version, result.Idempotent}, nil
	}
	for _, dir := range []string{project.Workspace.Knowledge, project.Workspace.Proposals} {
		info, err := os.Lstat(dir)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			return nil, fmt.Errorf("managed knowledge directory is invalid")
		}
	}
	inbox := knowledge.NewReviewInbox(project.Workspace.Proposals, project.Knowledge)
	result, err := inbox.Decide(ctx, knowledge.DecisionRequest{
		ProposalID: input.ID, Action: knowledge.DecisionAction(input.Action), ExpectedVersion: input.Version,
		IdempotencyKey: input.IdempotencyKey, PrincipalID: knowledge.LocalPrincipalID,
	}, time.Now())
	if err != nil {
		return nil, err
	}
	return struct {
		Proposal   knowledge.Proposal `json:"proposal"`
		Version    string             `json:"version"`
		Idempotent bool               `json:"idempotent"`
	}{result.Proposal, result.Version, result.Idempotent}, nil
}

func newWorker() *worker { return &worker{projects: make(map[string]*application.Project)} }

func projectHealth(ctx context.Context, project *application.Project) (doctor.Report, error) {
	release, err := project.ReadGuard(ctx)
	if err != nil {
		return doctor.Report{}, err
	}
	defer release()
	if err := project.Store.RequirePublishedGeneration(); err != nil {
		return doctor.Report{}, err
	}
	return doctor.Run(project.Store, config.DefaultRules(), doctor.Options{Root: project.Workspace.Root, Ignore: project.Config.Ignore})
}

func (w *worker) close() {
	w.stopDrain()
	for key, project := range w.projects {
		_ = project.Close()
		delete(w.projects, key)
	}
	w.recent = nil
}

func (w *worker) query(ctx context.Context, req request) (response, error) {
	if req.Root == "" || req.State == "" {
		return response{}, fmt.Errorf("root and state are required")
	}
	w.stopDrain()
	key := req.Root + "\x00" + req.State
	project := w.projects[key]
	if project == nil {
		var err error
		project, err = application.OpenManagedProject(ctx, req.Root, req.State)
		if err != nil {
			return response{}, err
		}
		if len(w.recent) == maxOpenProjects {
			oldest := w.recent[0]
			_ = w.projects[oldest].Close()
			delete(w.projects, oldest)
			w.recent = w.recent[1:]
		}
		w.projects[key] = project
	} else if err := project.RefreshManagedProject(ctx); err != nil {
		return response{}, err
	}
	for i, existing := range w.recent {
		if existing == key {
			w.recent = append(w.recent[:i], w.recent[i+1:]...)
			break
		}
	}
	w.recent = append(w.recent, key)
	result, err := queryProject(ctx, project, req)
	if err == nil {
		w.startDrain(project)
	}
	return result, err
}

func run(ctx context.Context, req request) (response, error) {
	if req.Root == "" || req.State == "" {
		return response{}, fmt.Errorf("root and state are required")
	}
	project, err := application.OpenManagedProject(ctx, req.Root, req.State)
	if err != nil {
		return response{}, err
	}
	defer project.Close()
	return queryProject(ctx, project, req)
}

func queryProject(ctx context.Context, project *application.Project, req request) (response, error) {
	querier := project.Query
	if info := project.RootIdentity(); info != nil {
		querier = querier.WithRootIdentity(info)
	}
	var value any
	var err error
	switch req.Operation {
	case "find":
		var hits []store.SymbolHit
		hits, err = querier.FindSymbol(req.Query)
		if err == nil {
			type hitWithDeclaration struct {
				store.SymbolHit
				Declaration string `json:"declaration,omitempty"`
			}
			results := make([]hitWithDeclaration, 0, len(hits))
			count := 0
			for _, hit := range hits {
				item := hitWithDeclaration{SymbolHit: hit}
				if hit.Name == req.Query && hit.Kind == "variable" && hit.Line == hit.EndLine && count < 3 {
					count++
					definition, defErr := querier.Definition(project.Workspace.Root, strconv.FormatInt(hit.ID, 10))
					if defErr == nil {
						lines := strings.Split(definition.Code, "\n")
						offset := hit.Line - definition.LineStart
						if offset >= 0 && offset < len(lines) && len(lines[offset]) <= 512 {
							item.Declaration = strings.TrimSpace(lines[offset])
						}
					}
				}
				results = append(results, item)
			}
			value = results
		}
	case "definition":
		value, err = querier.Definition(project.Workspace.Root, req.Query)
	case "references":
		querier := querier
		if req.CargoFeatures != nil && req.CargoPackageFeatures != nil {
			return response{}, fmt.Errorf("cargo feature contexts cannot be combined")
		}
		if req.CargoPackageFeatures != nil {
			querier, err = querier.WithCargoPackageFeatures(req.CargoPackageFeatures)
			if err != nil {
				return response{}, err
			}
		} else if req.CargoFeatures != nil {
			querier = querier.WithCargoFeatures(*req.CargoFeatures)
		}
		if req.RustCfg != nil {
			querier, err = querier.WithRustCfg(*req.RustCfg)
			if err != nil {
				return response{}, err
			}
		}
		limit := req.ReferenceLimit
		if limit == 0 {
			limit = 40
		}
		if req.ReferenceCursor != "" {
			if req.ReferenceOffset != 0 || req.ReferenceGeneration != "" {
				return response{}, fmt.Errorf("reference cursor cannot be combined with offset or generation")
			}
			value, err = querier.ReferencesPageCursor(req.Query, req.ReferenceCursor, limit)
		} else {
			value, err = querier.ReferencesPageGeneration(req.Query, req.ReferenceOffset, limit, req.ReferenceGeneration)
		}
	case "outline":
		value, err = querier.Outline(req.Query)
	case "callers":
		value, err = querier.FindCallers(req.Query)
	case "callees":
		value, err = querier.FindCallees(req.Query)
	case "impact":
		value, err = querier.BlastSummarize(req.Query)
	case "changed":
		value, err = changedFiles(ctx, project)
	case "wip":
		var sizes map[string]int64
		sizes, err = project.Store.FileSizes()
		if err == nil {
			indexed := make(map[string]bool, len(sizes))
			for path := range sizes {
				indexed[path] = true
			}
			value, err = wip.Investigate(ctx, project.Workspace.Root, indexed, querier, wip.Options{ExpectedRoot: project.RootIdentity()})
		}
	case "doctor":
		value, err = projectHealth(ctx, project)
	case "entrypoints":
		value, err = querier.EntrypointsFor(req.Query)
	case "tests":
		value, err = querier.TestsFor(req.Query)
	case "knowledge-list":
		value, err = listKnowledge(ctx, project, "")
	case "knowledge-show":
		value, err = listKnowledge(ctx, project, req.Query)
	case "knowledge-lint":
		value, err = lintKnowledge(project)
	case "knowledge-proposals":
		value, err = reviewKnowledge(project, "")
	case "knowledge-proposal-show":
		value, err = reviewKnowledge(project, req.Query)
	case "knowledge-propose":
		value, err = proposeKnowledge(project, req.Proposal)
	case "knowledge-decide":
		value, err = decideKnowledge(ctx, project, req.Decision)
	case "search":
		value, err = querier.SimilarCode(ctx, req.Query)
	case "context":
		value, err = project.Context.Search(contextpacket.Request{Question: req.Query, Mode: contextpacket.ModeCompact, BudgetTokens: 1800})
	case "review-plan":
		var plan review.Plan
		request := review.PlanRequest{ForceStructured: true}
		if req.Review != nil {
			request.Commit, request.Base, request.Head = req.Review.Commit, req.Review.Base, req.Review.Head
		}
		plan, err = project.Review.Plan(ctx, request)
		plan.NextCommands = hyakkiReviewCommands(plan.NextCommands)
		value = plan
	case "review-unit":
		parts := strings.Split(req.Query, "/")
		if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
			return response{}, fmt.Errorf("review unit requires review-id/unit-id")
		}
		var unit review.UnitPacket
		unit, err = project.Review.UnitPacket(ctx, parts[0], parts[1], review.UnitRequest{})
		unit.NextCommands = hyakkiReviewCommands(unit.NextCommands)
		value = unit
	case "review-check":
		if len(req.Report) == 0 || len(req.Report) > 16<<20 {
			return response{}, fmt.Errorf("review report must be between 1 byte and 16 MiB")
		}
		if trimmed := bytes.TrimSpace(req.Report); len(trimmed) == 0 || trimmed[0] != '{' {
			return response{}, fmt.Errorf("review report must be a JSON object")
		}
		decoder := json.NewDecoder(bytes.NewReader(req.Report))
		decoder.DisallowUnknownFields()
		var report review.Report
		if err := decoder.Decode(&report); err != nil {
			value = review.CheckResult{Schema: review.CheckSchemaV1, ReviewID: req.Query, Status: review.CheckInvalid, Problems: []string{"invalid review report: " + err.Error()}}
			break
		}
		var trailing json.RawMessage
		if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
			return response{}, fmt.Errorf("review report must contain one JSON object")
		}
		var checked review.CheckResult
		checked, err = project.Review.Check(ctx, req.Query, report)
		var checkErr *review.CheckError
		if errors.As(err, &checkErr) && checked.Schema != "" {
			err = nil
		}
		value = checked
	case "overview":
		value, err = querier.Overview()
	case "status":
		var status query.Status
		status, err = querier.Status()
		value = struct {
			Counts    store.Counts           `json:"counts"`
			LastIndex string                 `json:"last_index"`
			AIEnabled bool                   `json:"ai_enabled"`
			Semantic  query.SemanticCoverage `json:"semantic"`
		}{status.Counts, status.LastIndex, status.AIEnabled, status.Semantic}
	default:
		return response{}, fmt.Errorf("unknown operation")
	}
	if err != nil {
		return response{}, err
	}
	result, err := json.Marshal(value)
	if err != nil {
		return response{}, err
	}
	measurement, err := project.Store.MeasureAnswer(value)
	if err != nil {
		return response{}, err
	}
	return response{Result: result, Measurement: measurement}, nil
}

func hyakkiReviewCommands(commands []review.NextCommand) []review.NextCommand {
	result := make([]review.NextCommand, 0, len(commands))
	for _, command := range commands {
		if strings.HasPrefix(command.Command, "prowl review unit ") {
			command.Command = strings.Replace(command.Command, "prowl review unit ", "hyakki code review-unit ", 1)
			result = append(result, command)
		} else if strings.HasPrefix(command.Command, "prowl review check --review ") {
			command.Command = strings.Replace(command.Command, "prowl review check --review ", "hyakki code review-check ", 1)
			result = append(result, command)
		}
	}
	return result
}

func main() {
	if len(os.Args) == 2 && os.Args[1] == "--worker" {
		if err := serve(context.Background(), os.Stdin, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	var req request
	if err := json.NewDecoder(io.LimitReader(os.Stdin, (16<<20)+(64<<10))).Decode(&req); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	var result response
	var err error
	if len(os.Args) == 2 && os.Args[1] == "--ephemeral" {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		result, err = runEphemeral(ctx, req)
		stop()
	} else {
		result, err = run(context.Background(), req)
	}
	if err != nil {
		if errors.Is(err, os.ErrPermission) {
			fmt.Fprintln(os.Stderr, "code intelligence could not read required files; no results were returned")
		} else {
			fmt.Fprintln(os.Stderr, err)
		}
		os.Exit(1)
	}
	if err := json.NewEncoder(os.Stdout).Encode(result); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
