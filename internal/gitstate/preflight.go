package gitstate

import (
	"fmt"
	"strings"
)

type Request struct {
	Action string
	Expect string
	Owned  []string
	Source string
	Remote string
	Target string
}

func (r Request) Validate() error {
	if r.Action != "commit" && r.Action != "publish" {
		return fmt.Errorf("action must be commit or publish")
	}
	if !validCandidate(r.Expect) {
		return fmt.Errorf("--expect requires a candidate_id from prowl git status")
	}
	if len(r.Owned) > maxPaths {
		return fmt.Errorf("too many declared paths")
	}
	for _, p := range r.Owned {
		if !validPath(p) {
			return fmt.Errorf("owned paths must be literal repository-relative file paths")
		}
	}
	if r.Action == "commit" {
		if len(r.Owned) == 0 {
			return fmt.Errorf("commit preflight requires explicit --owned paths")
		}
		if r.Source != "" || r.Remote != "" || r.Target != "" {
			return fmt.Errorf("publication flags require --action publish")
		}
	} else {
		if len(r.Owned) > 0 {
			return fmt.Errorf("--owned applies only to commit preflight")
		}
		if !validOID(r.Source) || !validRemote(r.Remote) || !validTarget(r.Target) {
			return fmt.Errorf("publish requires a full --source commit OID, --remote alias, and --target refs/heads/<branch>")
		}
	}
	return nil
}
func validRemote(s string) bool {
	if s == "" || strings.HasPrefix(s, "-") {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("._-/", r)) {
			return false
		}
	}
	return true
}
func validTarget(s string) bool {
	if !strings.HasPrefix(s, "refs/heads/") || strings.HasSuffix(s, "/") || strings.HasSuffix(s, ".") || strings.Contains(s, "..") || strings.Contains(s, "@{") || strings.Contains(s, "//") {
		return false
	}
	for _, r := range s {
		if r <= 32 || r == 127 || strings.ContainsRune("~^:?*[\\", r) {
			return false
		}
	}
	for _, part := range strings.Split(s, "/") {
		if strings.HasPrefix(part, ".") || strings.HasSuffix(part, ".lock") {
			return false
		}
	}
	return s != "refs/heads/"
}

type Blocker struct {
	Code  string   `json:"code"`
	Count int      `json:"count"`
	Paths []string `json:"paths,omitempty"`
}
type Preflight struct {
	Schema        string    `json:"schema"`
	Action        string    `json:"action"`
	OK            bool      `json:"ok"`
	CandidateID   string    `json:"candidate_id"`
	Head          string    `json:"head,omitempty"`
	IndexID       string    `json:"index_id"`
	Source        string    `json:"source,omitempty"`
	Remote        string    `json:"remote,omitempty"`
	Target        string    `json:"target,omitempty"`
	Blockers      []Blocker `json:"blockers"`
	Ownership     string    `json:"ownership"`
	Authorization string    `json:"authorization"`
	Verification  string    `json:"verification"`
	RemoteState   string    `json:"remote_state"`
	Notice        string    `json:"notice"`
}

// Check compares the actual standard Git index to the host-declared scope. It
// cannot attribute authorship, review a private host index, or authorize writes.
func Check(s Snapshot, r Request) (Preflight, error) {
	if err := r.Validate(); err != nil {
		return Preflight{}, err
	}
	if s.Remaining != 0 || s.Counts.Changed != len(s.Paths) {
		return Preflight{}, fmt.Errorf("preflight requires an unpaginated inspection")
	}
	out := Preflight{Schema: "prowl.git.preflight/v1", Action: r.Action, CandidateID: s.CandidateID, Head: s.Head, IndexID: s.IndexID, Source: r.Source, Remote: r.Remote, Target: r.Target, Blockers: []Blocker{}, Ownership: "host-declared paths only; Git cannot prove authorship or shared-file hunk ownership", Authorization: "not evaluated; host/user approval required for every write", Verification: "not evaluated; exact candidate review, tests and normal mutation hooks remain required", RemoteState: "not checked; local refs do not prove remote freshness or delivery", Notice: notice}
	block := func(code string, paths []string, count int) {
		if len(paths) > 8 {
			paths = paths[:8]
		}
		out.Blockers = append(out.Blockers, Blocker{Code: code, Paths: paths, Count: count})
	}
	if s.CandidateID != r.Expect {
		block("stale_candidate", nil, 1)
	}
	if s.Counts.Conflicts > 0 {
		block("unresolved_conflicts", nil, s.Counts.Conflicts)
	}
	if len(s.Operations) > 0 {
		block("operation_in_progress", s.Operations, len(s.Operations))
	}
	if s.Detached {
		block("detached_head", nil, 1)
	}
	if r.Action == "commit" {
		if s.Counts.Staged == 0 {
			block("nothing_staged", nil, 1)
		}
		owned := map[string]bool{}
		for _, p := range r.Owned {
			owned[p] = true
		}
		var unrelated []string
		for _, entry := range s.Paths {
			if entry.Staged && !owned[entry.Path] {
				unrelated = append(unrelated, entry.Path)
			}
		}
		if len(unrelated) > 0 {
			block("unrelated_staged_paths", unrelated, len(unrelated))
		}
	} else {
		if s.Unborn || s.Head != r.Source {
			block("source_not_current_head", nil, 1)
		}
		exists := false
		for _, remote := range s.Remotes {
			if remote == r.Remote {
				exists = true
			}
		}
		if !exists {
			block("unknown_remote_alias", nil, 1)
		}
	}
	out.OK = len(out.Blockers) == 0
	return out, nil
}
