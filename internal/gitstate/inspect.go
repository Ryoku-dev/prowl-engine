package gitstate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/neur0map/prowl/internal/review"
)

const outputLimit = 16 << 20
const notice = "Read-only point-in-time evidence, not authorization, authorship, review, test, hook, or deployment proof. Candidate pins HEAD, branch, complete index entries, operation flags and status metadata, not unstaged/untracked file bodies. No lock protects a later host action. Remote state is not checked."

// Inspect uses two matching metadata captures and rejects concurrent changes.
// It requires a Git worktree, not a Prowl workspace or a source-index refresh.
func Inspect(ctx context.Context, start string) (Snapshot, error) {
	if start == "" {
		start = "."
	}
	start, err := filepath.Abs(start)
	if err != nil {
		return Snapshot{}, err
	}
	handle, err := os.Open(start)
	if err != nil {
		return Snapshot{}, err
	}
	defer handle.Close()
	runner := review.ExecGit{Timeout: 5 * time.Second, WorkspaceRoot: start, WorkspaceHandle: handle}
	out, err := runner.Output(ctx, start, 1<<20, "rev-parse", "--show-toplevel")
	if err != nil {
		return Snapshot{}, err
	}
	root := strings.TrimSuffix(string(out), "\n")
	if !filepath.IsAbs(root) {
		return Snapshot{}, fmt.Errorf("Git did not return an absolute worktree root")
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return Snapshot{}, err
	}
	repo, err := os.Open(root)
	if err != nil {
		return Snapshot{}, err
	}
	defer repo.Close()
	runner.WorkspaceRoot = root
	runner.WorkspaceHandle = repo
	out, err = runner.Output(ctx, root, 1<<20, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return Snapshot{}, err
	}
	gitDir := strings.TrimSuffix(string(out), "\n")
	if !filepath.IsAbs(gitDir) {
		return Snapshot{}, fmt.Errorf("Git did not return an absolute metadata directory")
	}
	metadata, err := os.OpenRoot(gitDir)
	if err != nil {
		return Snapshot{}, err
	}
	defer metadata.Close()
	first, err := capture(ctx, runner, root, gitDir, metadata)
	if err != nil {
		return Snapshot{}, err
	}
	second, err := capture(ctx, runner, root, gitDir, metadata)
	if err != nil {
		return Snapshot{}, err
	}
	if first.CandidateID != second.CandidateID {
		return Snapshot{}, ErrConcurrent
	}
	return second, nil
}

func capture(ctx context.Context, runner review.ExecGit, root, gitDir string, metadata *os.Root) (Snapshot, error) {
	status, err := runner.Output(ctx, root, outputLimit, "status", "--porcelain=v2", "--branch", "--untracked-files=all", "--no-renames", "--ignore-submodules=none", "-z", "--")
	if err != nil {
		return Snapshot{}, err
	}
	s, err := parseStatus(status)
	if err != nil {
		return Snapshot{}, err
	}
	index, err := runner.Output(ctx, root, outputLimit, "ls-files", "--stage", "-z")
	if err != nil {
		return Snapshot{}, err
	}
	if err := validateIndex(index); err != nil {
		return Snapshot{}, err
	}
	s.Root = root
	s.GitDir = gitDir
	s.Notice = notice
	for _, marker := range []string{"MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD", "rebase-merge", "rebase-apply", "sequencer", "BISECT_START", "index.lock"} {
		if _, err := metadata.Lstat(marker); err == nil {
			s.Operations = append(s.Operations, marker)
		} else if !errors.Is(err, os.ErrNotExist) {
			return Snapshot{}, err
		}
	}
	if s.Upstream != nil && s.Upstream.Ref != "" {
		value, err := runner.Output(ctx, root, 1<<20, "rev-parse", "--verify", "--quiet", "--end-of-options", "@{upstream}^{commit}")
		if err != nil {
			var exit *review.GitExitError
			if !errors.As(err, &exit) || exit.Code != 1 {
				return Snapshot{}, err
			}
			s.Upstream.Freshness = "local tracking ref unresolved or missing; remote not checked"
		} else {
			s.Upstream.OID = strings.TrimSuffix(string(value), "\n")
			if !validOID(s.Upstream.OID) {
				return Snapshot{}, fmt.Errorf("invalid upstream object identity")
			}
		}
	}
	remotes, err := runner.Output(ctx, root, 1<<20, "remote")
	if err != nil {
		return Snapshot{}, err
	}
	for _, name := range bytes.Split(bytes.TrimSuffix(remotes, []byte{'\n'}), []byte{'\n'}) {
		if len(name) > 0 {
			s.Remotes = append(s.Remotes, string(name))
		}
	}
	digest := sha256.Sum256(index)
	s.IndexID = "git.index.v1:" + hex.EncodeToString(digest[:])
	// Hash the full, sorted records before presentation pagination. Repeated calls
	// do not inherit volatile timestamps or inspect file bodies outside the index.
	canonical, err := json.Marshal(s)
	if err != nil {
		return Snapshot{}, err
	}
	digest = sha256.Sum256(canonical)
	s.CandidateID = "git.candidate.v1:" + hex.EncodeToString(digest[:])
	return s, nil
}
