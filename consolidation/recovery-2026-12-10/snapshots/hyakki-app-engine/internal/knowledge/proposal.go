package knowledge

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/neur0map/prowl/internal/boundedio"
)

// Proposal is a reviewable candidate durable-knowledge change.
type Proposal struct {
	ID            string         `json:"id"`
	Operation     string         `json:"operation"`
	TargetPath    string         `json:"target_path"`
	CandidatePath string         `json:"candidate_path"`
	BaseHash      string         `json:"base_hash,omitempty"`
	Status        string         `json:"status"`
	Author        string         `json:"author,omitempty"`
	CreatedAt     string         `json:"created_at"`
	ReviewedAt    string         `json:"reviewed_at,omitempty"`
	Decision      *DecisionAudit `json:"decision,omitempty"`
}

// ReviewInbox manages filesystem proposals separately from accepted knowledge.
type ReviewInbox struct {
	Root          string
	Repository    *Repository
	pinnedRoot    *os.Root
	domainRoot    *os.Root
	inboxBinding  string
	bundleBinding string
	// afterCanonicalWrite is a package-private fault-injection seam used to
	// verify transactional rollback after the first canonical mutation.
	afterCanonicalWrite func() error
	// afterCanonicalWrites simulates a process interruption after all canonical
	// files are durable but before the proposal audit is committed.
	afterCanonicalWrites func()
	proposalWriteStage   func(string) error
}

func NewReviewInbox(root string, repository *Repository) *ReviewInbox {
	return &ReviewInbox{Root: root, Repository: repository}
}

// NewPinnedReviewInbox borrows root for the duration of all inbox operations.
func NewPinnedReviewInbox(root *os.Root, repository *Repository, domain *os.Root) *ReviewInbox {
	return &ReviewInbox{pinnedRoot: root, Repository: repository, domainRoot: domain}
}

// NewPinnedProjectReviewInbox verifies both directories still belong to domain after acquiring the workspace lock.
func NewPinnedProjectReviewInbox(root *os.Root, repository *Repository, domain *os.Root, inboxPath, bundlePath string) (*ReviewInbox, error) {
	validate := func(path string) bool {
		clean := filepath.Clean(path)
		return path != "" && clean != "." && !filepath.IsAbs(clean) && clean != ".." && !strings.HasPrefix(filepath.ToSlash(clean), "../")
	}
	if !validate(inboxPath) || !validate(bundlePath) {
		return nil, errors.New("invalid knowledge directory binding")
	}
	return &ReviewInbox{pinnedRoot: root, Repository: repository, domainRoot: domain, inboxBinding: filepath.Clean(inboxPath), bundleBinding: filepath.Clean(bundlePath)}, nil
}

func (inbox *ReviewInbox) openRoot() (*os.Root, error) {
	if inbox.pinnedRoot != nil {
		return inbox.pinnedRoot.OpenRoot(".")
	}
	return os.OpenRoot(inbox.Root)
}

func (inbox *ReviewInbox) readRootFile(path string, limit int64) ([]byte, error) {
	root, err := inbox.openRoot()
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return readFileInRoot(root, path, limit)
}

// Propose validates and stores a candidate without changing accepted knowledge.
func (inbox *ReviewInbox) Propose(candidateFile, targetPath, author, sourceRoot string, resolve SymbolResolver, now time.Time) (*Proposal, string, error) {
	if inbox.Repository == nil || inbox.Repository.Codec == nil {
		return nil, "", fmt.Errorf("knowledge repository is required")
	}
	data, err := readRegularFile(candidateFile, MaxDocumentBytes)
	if err != nil {
		return nil, "", err
	}
	root, _ := os.OpenRoot(sourceRoot)
	if root != nil {
		defer root.Close()
	}
	return inbox.ProposeData(data, targetPath, author, root, resolve, now)
}

// ProposeData stores a validated candidate using pinned inbox and evidence roots.
func (inbox *ReviewInbox) ProposeData(data []byte, targetPath, author string, sourceRoot *os.Root, resolve SymbolResolver, now time.Time) (*Proposal, string, error) {
	return inbox.ProposeDataContext(context.Background(), data, targetPath, author, sourceRoot, resolve, now)
}

// ProposeDataContext permits cancellation while waiting for the transaction lock.
func (inbox *ReviewInbox) ProposeDataContext(ctx context.Context, data []byte, targetPath, author string, sourceRoot *os.Root, resolve SymbolResolver, now time.Time) (result *Proposal, diff string, resultErr error) {
	if inbox == nil || inbox.Repository == nil || inbox.Repository.Codec == nil {
		return nil, "", fmt.Errorf("knowledge repository is required")
	}
	if int64(len(data)) > MaxDocumentBytes {
		return nil, "", fmt.Errorf("knowledge candidate exceeds limit")
	}
	if inbox.pinnedRoot != nil {
		unlock, err := inbox.lockPinnedTransaction(ctx)
		if err != nil {
			return nil, "", err
		}
		defer unlock()
		defer func() {
			if err := inbox.checkProjectBinding(); err != nil {
				result = nil
				diff = ""
				resultErr = errors.Join(resultErr, err)
			}
		}()
	}
	_, clean, err := inbox.Repository.resolve(targetPath)
	if err != nil {
		return nil, "", err
	}
	if base := strings.ToLower(filepath.Base(clean)); base == "index.md" || base == "log.md" {
		return nil, "", fmt.Errorf("knowledge target is reserved: %s", clean)
	}
	doc, err := inbox.Repository.Codec.Parse(clean, data)
	if err != nil {
		return nil, "", err
	}
	FillMissingAnchorHashesRoot(doc, sourceRoot, resolve)
	normalized, err := inbox.Repository.Codec.Marshal(doc)
	if err != nil {
		return nil, "", err
	}
	operation := "create"
	baseHash := ""
	old, readErr := inbox.Repository.ReadBundleFile(clean)
	if readErr == nil {
		operation = "update"
		hash := sha256.Sum256(old)
		baseHash = hex.EncodeToString(hash[:])
	} else if !os.IsNotExist(readErr) {
		return nil, "", readErr
	}
	sum := sha256.Sum256(append(append([]byte(clean+"\x00"), normalized...), []byte(now.UTC().Format(time.RFC3339Nano))...))
	id := hex.EncodeToString(sum[:])[:20]
	if inbox.pinnedRoot == nil {
		if err := os.MkdirAll(inbox.Root, 0o755); err != nil {
			return nil, "", err
		}
	}
	root, err := inbox.openRoot()
	if err != nil {
		return nil, "", err
	}
	defer root.Close()
	if err := root.Mkdir(id, 0o755); err != nil {
		if os.IsExist(err) {
			return nil, "", fmt.Errorf("proposal already exists: %s", id)
		}
		return nil, "", err
	}
	proposalDirectory, err := root.OpenRoot(id)
	if err != nil {
		_ = root.Remove(id)
		return nil, "", err
	}
	defer proposalDirectory.Close()
	committed := false
	defer func() {
		if committed {
			return
		}
		_ = proposalDirectory.Remove("candidate.md")
		_ = proposalDirectory.Remove("proposal.json")
		original, originalErr := proposalDirectory.Stat(".")
		current, currentErr := root.Stat(id)
		if originalErr == nil && currentErr == nil && os.SameFile(original, current) {
			_ = root.Remove(id)
		}
	}()
	candidatePath := filepath.ToSlash(filepath.Join(id, "candidate.md"))
	proposal := &Proposal{
		ID: id, Operation: operation, TargetPath: clean, CandidatePath: candidatePath,
		BaseHash: baseHash, Status: "proposed", Author: author, CreatedAt: now.UTC().Format(time.RFC3339),
	}
	if inbox.proposalWriteStage != nil {
		if err := inbox.proposalWriteStage("before-candidate"); err != nil {
			return nil, "", err
		}
	}
	if err := atomicWriteInRoot(root, candidatePath, normalized, 0o644); err != nil {
		return nil, "", err
	}
	if inbox.proposalWriteStage != nil {
		if err := inbox.proposalWriteStage("before-metadata"); err != nil {
			return nil, "", err
		}
	}
	if err := inbox.writeProposal(proposal); err != nil {
		return nil, "", err
	}
	if inbox.proposalWriteStage != nil {
		if err := inbox.proposalWriteStage("after-metadata"); err != nil {
			return nil, "", err
		}
	}
	committed = true
	return proposal, documentDiff(clean, old, normalized), nil
}

// List returns proposal metadata in creation/ID order.
func (inbox *ReviewInbox) List() ([]Proposal, error) {
	root, err := inbox.openRoot()
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer root.Close()
	dir, err := root.Open(".")
	if err != nil {
		return nil, err
	}
	entries, err := dir.ReadDir(-1)
	_ = dir.Close()
	if err != nil {
		return nil, err
	}
	var proposals []Proposal
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		proposal, err := inbox.load(entry.Name())
		if err != nil {
			return nil, err
		}
		proposals = append(proposals, *proposal)
	}
	sort.Slice(proposals, func(i, j int) bool {
		if proposals[i].CreatedAt == proposals[j].CreatedAt {
			return proposals[i].ID < proposals[j].ID
		}
		return proposals[i].CreatedAt < proposals[j].CreatedAt
	})
	return proposals, nil
}

// Diff returns the deterministic review diff for a proposal.
func (inbox *ReviewInbox) Diff(id string) (string, error) {
	proposal, err := inbox.load(id)
	if err != nil {
		return "", err
	}
	candidate, err := inbox.readRootFile(proposal.CandidatePath, MaxDocumentBytes)
	if err != nil {
		return "", err
	}
	old, err := inbox.Repository.ReadBundleFile(proposal.TargetPath)
	if err != nil && !os.IsNotExist(err) {
		return "", err
	}
	return documentDiff(proposal.TargetPath, old, candidate), nil
}

func (inbox *ReviewInbox) accept(id string, now time.Time, decision *DecisionAudit) (*Proposal, error) {
	proposal, err := inbox.load(id)
	if err != nil {
		return nil, err
	}
	if proposal.Status != "proposed" {
		return nil, fmt.Errorf("proposal %s is %s", id, proposal.Status)
	}
	candidate, err := inbox.readRootFile(proposal.CandidatePath, MaxDocumentBytes)
	if err != nil {
		return nil, err
	}
	doc, err := inbox.Repository.Codec.Parse(proposal.TargetPath, candidate)
	if err != nil {
		return nil, err
	}
	current, currentErr := inbox.Repository.ReadBundleFile(proposal.TargetPath)
	if proposal.Operation == "create" {
		if currentErr == nil {
			return nil, fmt.Errorf("proposal target now exists: %s", proposal.TargetPath)
		}
		if !os.IsNotExist(currentErr) {
			return nil, currentErr
		}
	} else {
		if currentErr != nil {
			return nil, fmt.Errorf("proposal target is unavailable: %s: %w", proposal.TargetPath, currentErr)
		}
		hash := sha256.Sum256(current)
		if proposal.BaseHash == "" || !strings.EqualFold(proposal.BaseHash, hex.EncodeToString(hash[:])) {
			return nil, fmt.Errorf("proposal target changed after review was created: %s", proposal.TargetPath)
		}
	}
	transaction, err := inbox.prepareAcceptTransaction(*proposal, candidate, doc, decision, now)
	if err != nil {
		return nil, err
	}
	if err := inbox.writeDecisionTransaction(transaction); err != nil {
		return nil, err
	}
	rollback := func(cause error) error {
		external, rollbackErr := restoreDecisionTransactionSnapshots(inbox.Repository, volatileSnapshots(transaction.Snapshots), volatileSnapshots(transaction.Results))
		if rollbackErr != nil {
			return errors.Join(cause, fmt.Errorf("proposal rollback failed: %w", rollbackErr))
		}
		if removeErr := inbox.removeDecisionTransaction(id); removeErr != nil {
			return errors.Join(cause, fmt.Errorf("proposal rollback cleanup failed: %w", removeErr))
		}
		if external {
			return errors.Join(cause, ErrProposalVersionConflict)
		}
		return cause
	}
	original := volatileSnapshots(transaction.Snapshots)
	results := volatileSnapshots(transaction.Results)
	if err := inbox.writeCanonicalSnapshots(results[:1], original[:1]); err != nil {
		return nil, rollback(err)
	}
	if inbox.afterCanonicalWrite != nil {
		if err := inbox.afterCanonicalWrite(); err != nil {
			return nil, rollback(err)
		}
	}
	if err := inbox.writeCanonicalSnapshots(results[1:], original[1:]); err != nil {
		return nil, rollback(err)
	}
	transaction.Stage = decisionTransactionCanonical
	if err := inbox.writeDecisionTransaction(transaction); err != nil {
		return nil, rollback(err)
	}
	if inbox.afterCanonicalWrites != nil {
		inbox.afterCanonicalWrites()
	}
	if err := inbox.writeProposal(&transaction.Proposal); err != nil {
		return nil, rollback(err)
	}
	if err := inbox.removeDecisionTransaction(id); err != nil {
		return nil, err
	}
	return &transaction.Proposal, nil
}

func (inbox *ReviewInbox) reject(id string, now time.Time, decision *DecisionAudit) (*Proposal, error) {
	proposal, err := inbox.load(id)
	if err != nil {
		return nil, err
	}
	if proposal.Status != "proposed" {
		return nil, fmt.Errorf("proposal %s is %s", id, proposal.Status)
	}
	proposal.Status = "rejected"
	proposal.ReviewedAt = now.UTC().Format(time.RFC3339)
	proposal.Decision = decision
	if err := inbox.writeProposal(proposal); err != nil {
		return nil, err
	}
	return proposal, nil
}

func (inbox *ReviewInbox) load(id string) (*Proposal, error) {
	return inbox.loadBounded(id, MaxDocumentBytes)
}

func (inbox *ReviewInbox) loadBounded(id string, limit int64) (*Proposal, error) {
	if id == "" || filepath.Base(id) != id || strings.ContainsAny(id, `/\\`) {
		return nil, fmt.Errorf("invalid proposal id %q", id)
	}
	data, err := inbox.readRootFile(filepath.ToSlash(filepath.Join(id, "proposal.json")), limit)
	if err != nil {
		return nil, err
	}
	var proposal Proposal
	if err := json.Unmarshal(data, &proposal); err != nil {
		return nil, err
	}
	if proposal.ID != id {
		return nil, fmt.Errorf("proposal id mismatch: requested %s, found %s", id, proposal.ID)
	}
	return &proposal, nil
}

func (inbox *ReviewInbox) writeProposal(proposal *Proposal) error {
	data, err := json.MarshalIndent(proposal, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	root, err := inbox.openRoot()
	if err != nil {
		return err
	}
	defer root.Close()
	return atomicWriteInRoot(root, filepath.ToSlash(filepath.Join(proposal.ID, "proposal.json")), data, 0o644)
}

func documentDiff(path string, old, candidate []byte) string {
	var out strings.Builder
	fmt.Fprintf(&out, "--- a/%s\n+++ b/%s\n@@ -1 +1 @@\n", filepath.ToSlash(path), filepath.ToSlash(path))
	for _, line := range splitDiffLines(old) {
		out.WriteString("-" + line + "\n")
	}
	for _, line := range splitDiffLines(candidate) {
		out.WriteString("+" + line + "\n")
	}
	return out.String()
}

func splitDiffLines(data []byte) []string {
	text := strings.TrimSuffix(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	if text == "" {
		return nil
	}
	return strings.Split(text, "\n")
}

type fileSnapshot struct {
	path   string
	data   []byte
	mode   os.FileMode
	exists bool
}

func snapshotBundleFiles(repository *Repository, paths ...string) ([]fileSnapshot, error) {
	root, err := repository.openRoot()
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return snapshotBundleFilesRoot(repository, root, paths...)
}

func snapshotBundleFilesRoot(repository *Repository, root *os.Root, paths ...string) ([]fileSnapshot, error) {
	out := make([]fileSnapshot, 0, len(paths))
	for _, path := range paths {
		_, clean, err := repository.resolve(path)
		if err != nil {
			return nil, err
		}
		file, err := boundedio.OpenRegular(root, filepath.FromSlash(clean))
		var data []byte
		if err == nil {
			data, err = readBoundedRegular(file, clean, MaxDocumentBytes)
			_ = file.Close()
		}
		if err != nil && !os.IsNotExist(err) {
			return nil, err
		}
		entry := fileSnapshot{path: filepath.ToSlash(path), data: data, exists: err == nil, mode: 0o644}
		if info, statErr := root.Lstat(filepath.FromSlash(path)); statErr == nil {
			entry.mode = info.Mode().Perm()
		}
		out = append(out, entry)
	}
	return out, nil
}

func restoreBundleSnapshots(repository *Repository, snapshots []fileSnapshot) error {
	root, err := repository.openRoot()
	if err != nil {
		return err
	}
	defer root.Close()
	var restoreErrors []error
	for _, snapshot := range snapshots {
		if snapshot.exists {
			if err := atomicWriteInRoot(root, snapshot.path, snapshot.data, snapshot.mode); err != nil {
				restoreErrors = append(restoreErrors, fmt.Errorf("restore %s: %w", snapshot.path, err))
			}
		} else {
			if err := root.Remove(filepath.FromSlash(snapshot.path)); err != nil && !os.IsNotExist(err) {
				restoreErrors = append(restoreErrors, fmt.Errorf("remove %s: %w", snapshot.path, err))
			}
		}
	}
	return errors.Join(restoreErrors...)
}

// ListContext reads a project inbox under the same lock as its writers.
func (inbox *ReviewInbox) ListContext(ctx context.Context) ([]Proposal, error) {
	if inbox.pinnedRoot == nil {
		return inbox.List()
	}
	unlock, err := inbox.lockPinnedTransactionMode(ctx, true)
	if err != nil {
		return nil, err
	}
	defer unlock()
	proposals, err := inbox.listProjectContext(ctx, 1000)
	if bindingErr := inbox.checkProjectBinding(); bindingErr != nil {
		return nil, errors.Join(err, bindingErr)
	}
	return proposals, err
}

func (inbox *ReviewInbox) listProjectContext(ctx context.Context, maxEntries int) ([]Proposal, error) {
	root, err := inbox.openRoot()
	if err != nil {
		return nil, err
	}
	defer root.Close()
	dir, err := root.Open(".")
	if err != nil {
		return nil, err
	}
	entries, err := dir.ReadDir(maxEntries + 1)
	_ = dir.Close()
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	if len(entries) > maxEntries {
		return nil, fmt.Errorf("knowledge proposal inbox exceeds %d entries", maxEntries)
	}
	var proposals []Proposal
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !entry.IsDir() {
			continue
		}
		proposal, err := inbox.loadBounded(entry.Name(), 64*1024)
		if err != nil {
			return nil, err
		}
		proposals = append(proposals, *proposal)
	}
	sort.Slice(proposals, func(i, j int) bool {
		if proposals[i].CreatedAt == proposals[j].CreatedAt {
			return proposals[i].ID < proposals[j].ID
		}
		return proposals[i].CreatedAt < proposals[j].CreatedAt
	})
	return proposals, ctx.Err()
}

// DescribeContext reads a project proposal under the same lock as its writers.
func (inbox *ReviewInbox) DescribeContext(ctx context.Context, id string) (ProposalState, error) {
	if inbox.pinnedRoot == nil {
		return inbox.Describe(id)
	}
	unlock, err := inbox.lockPinnedTransactionMode(ctx, true)
	if err != nil {
		return ProposalState{}, err
	}
	defer unlock()
	state, err := inbox.Describe(id)
	if bindingErr := inbox.checkProjectBinding(); bindingErr != nil {
		return ProposalState{}, errors.Join(err, bindingErr)
	}
	return state, err
}
