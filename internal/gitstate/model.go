// Package gitstate inspects the repository-wide Git candidate without indexing
// source, invoking hooks, accessing the network, or modifying version control.
package gitstate

import (
	"errors"
	"fmt"
	"path"
	"strings"
	"unicode/utf8"
)

const Schema = "prowl.git.state/v1"
const maxPaths = 20000

var ErrConcurrent = errors.New("git state changed during inspection; request a fresh snapshot")

type Entry struct {
	Path      string `json:"path"`
	Index     string `json:"index"`
	Worktree  string `json:"worktree"`
	Submodule string `json:"submodule,omitempty"`
	HeadOID   string `json:"head_oid,omitempty"`
	IndexOID  string `json:"index_oid,omitempty"`
	IndexMode string `json:"index_mode,omitempty"`
	Staged    bool   `json:"staged"`
	Unstaged  bool   `json:"unstaged"`
	Untracked bool   `json:"untracked"`
	Conflict  bool   `json:"conflict"`
}
type Counts struct {
	Changed   int `json:"changed"`
	Staged    int `json:"staged"`
	Unstaged  int `json:"unstaged"`
	Untracked int `json:"untracked"`
	Conflicts int `json:"conflicts"`
	Partial   int `json:"partially_staged"`
}
type Upstream struct {
	Ref       string `json:"ref"`
	OID       string `json:"oid,omitempty"`
	Ahead     *int   `json:"ahead,omitempty"`
	Behind    *int   `json:"behind,omitempty"`
	Freshness string `json:"freshness"`
}
type Snapshot struct {
	Schema      string    `json:"schema"`
	Root        string    `json:"root"`
	GitDir      string    `json:"git_dir"`
	CandidateID string    `json:"candidate_id"`
	IndexID     string    `json:"index_id"`
	Head        string    `json:"head,omitempty"`
	Branch      string    `json:"branch,omitempty"`
	Unborn      bool      `json:"unborn"`
	Detached    bool      `json:"detached"`
	Upstream    *Upstream `json:"upstream,omitempty"`
	Remotes     []string  `json:"remotes"`
	Operations  []string  `json:"operations"`
	Counts      Counts    `json:"counts"`
	Paths       []Entry   `json:"paths"`
	Remaining   int       `json:"remaining"`
	NextAfter   string    `json:"next_after,omitempty"`
	Notice      string    `json:"notice"`
}

// Page limits presentation only; callers must run preflight against a complete
// Inspect result, never a paginated copy. Counts and candidate identity stay full.
func (s Snapshot) Page(limit int, after string) (Snapshot, error) {
	if limit < 1 || limit > 1000 {
		return Snapshot{}, fmt.Errorf("path limit must be between 1 and 1000")
	}
	start := 0
	for start < len(s.Paths) && s.Paths[start].Path <= after {
		start++
	}
	end := min(start+limit, len(s.Paths))
	s.Remaining = len(s.Paths) - end
	s.Paths = s.Paths[start:end]
	s.NextAfter = ""
	if s.Remaining > 0 && len(s.Paths) > 0 {
		s.NextAfter = s.Paths[len(s.Paths)-1].Path
	}
	return s, nil
}

func validPath(p string) bool {
	return p != "" && p != "." && utf8.ValidString(p) && !strings.ContainsRune(p, 0) && !path.IsAbs(p) && path.Clean(p) == p && p != ".." && !strings.HasPrefix(p, "../")
}
func validOID(p string) bool {
	if len(p) != 40 && len(p) != 64 {
		return false
	}
	for _, r := range p {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f') {
			return false
		}
	}
	return true
}
func validCandidate(p string) bool {
	return strings.HasPrefix(p, "git.candidate.v1:") && len(p) == len("git.candidate.v1:")+64 && validOID(strings.TrimPrefix(p, "git.candidate.v1:"))
}
