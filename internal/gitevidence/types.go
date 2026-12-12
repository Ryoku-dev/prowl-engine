// Package gitevidence provides bounded, read-only evidence from pinned local Git
// objects. Provenance is not ownership or factual authority. No operation fetches,
// runs repository programs, reads filtered worktree content, or mutates Git state.
package gitevidence

import (
	"github.com/neur0map/prowl/internal/evidence"
)

// Snapshot identifies the exact commit and tree used by every operation.
type Snapshot struct {
	Root         string `json:"root"`
	RequestedRef string `json:"requested_ref"`
	Revision     string `json:"revision"`
	Tree         string `json:"tree"`
	Shallow      bool   `json:"shallow"`
}

type Commit struct {
	Commit  string `json:"commit"`
	Author  string `json:"author"`
	Date    string `json:"date"`
	Subject string `json:"subject"`
	File    string `json:"file,omitempty"`
}

// MergeScope makes Git's different traversal semantics visible to consumers.
// Path/pickaxe logs include every parent diff; line history uses Git's line walk.
type HistoryRequest struct {
	Path               string
	StartLine, EndLine int
	Symbol             string
	Pattern            string
	Regex              bool
	Limit              int
}
type HistoryResult struct {
	Snapshot   Snapshot          `json:"snapshot"`
	Coverage   evidence.Coverage `json:"coverage"`
	MergeScope string            `json:"merge_scope"`
	Commits    []Commit          `json:"commits"`
}

type SearchRequest struct {
	Paths   []string
	Pattern string
	Regex   bool
	Limit   int
}
type Match struct {
	Source evidence.Source `json:"source"`
	Text   string          `json:"text"`
}
type SearchResult struct {
	Snapshot Snapshot          `json:"snapshot"`
	Coverage evidence.Coverage `json:"coverage"`
	Matches  []Match           `json:"matches"`
}

type BlameRequest struct {
	Path               string
	StartLine, EndLine int
	Symbol             string
}
type Line struct {
	Revision     string `json:"revision"`
	OriginalLine int    `json:"original_line"`
	FinalLine    int    `json:"final_line"`
	OriginalPath string `json:"original_path"`
	Author       string `json:"author"`
	Text         string `json:"text"`
	Boundary     bool   `json:"boundary"`
}
type BlameResult struct {
	Snapshot Snapshot          `json:"snapshot"`
	Source   evidence.Source   `json:"source"`
	Coverage evidence.Coverage `json:"coverage"`
	Lines    []Line            `json:"lines"`
}

type Branch struct {
	Name     string `json:"name"`
	Revision string `json:"revision"`
}
type Worktree struct {
	Path     string `json:"path"`
	Revision string `json:"revision,omitempty"`
	Branch   string `json:"branch,omitempty"`
	Bare     bool   `json:"bare"`
	Detached bool   `json:"detached"`
	Locked   string `json:"locked,omitempty"`
	Prunable string `json:"prunable,omitempty"`
}
type Inspection struct {
	Snapshot  Snapshot          `json:"snapshot"`
	Coverage  evidence.Coverage `json:"coverage"`
	Branches  []Branch          `json:"branches"`
	Worktrees []Worktree        `json:"worktrees"`
}

type Symbol struct {
	Receiver  string          `json:"receiver,omitempty"`
	Name      string          `json:"name"`
	Kind      string          `json:"kind"`
	Parent    string          `json:"parent,omitempty"`
	Signature string          `json:"signature"`
	Source    evidence.Source `json:"source"`
	Text      string          `json:"text"`
}
type SymbolChange struct {
	Kind   string  `json:"kind"`
	Before *Symbol `json:"before,omitempty"`
	After  *Symbol `json:"after,omitempty"`
}
type FileChange struct {
	Path    string         `json:"path"`
	Status  string         `json:"status"`
	Reason  string         `json:"reason,omitempty"`
	Symbols []SymbolChange `json:"symbols"`
}
type Comparison struct {
	Base     Snapshot          `json:"base"`
	Head     Snapshot          `json:"head"`
	Coverage evidence.Coverage `json:"coverage"`
	Files    []FileChange      `json:"files"`
}
