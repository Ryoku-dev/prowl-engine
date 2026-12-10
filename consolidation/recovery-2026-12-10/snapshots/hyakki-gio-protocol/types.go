package protocol

import "time"

// IndexInfo describes one index.
type IndexInfo struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Root    string   `json:"root,omitempty"`
	Roots   []string `json:"roots,omitempty"`
	Kind    string   `json:"kind"`
	State   string   `json:"state"`
	Files   int      `json:"files"`
	Chunks  int      `json:"chunks"`
	Symbols int      `json:"symbols"`
	Vectors int      `json:"vectors"`
	// Languages counts the indexed files of each language, most first.
	Languages []Count    `json:"languages,omitempty"`
	Updated   *time.Time `json:"updated,omitempty"`
	Error     string     `json:"error,omitempty"`
}

// IndexAddParams registers a project folder.
type IndexAddParams struct {
	Path string `json:"path"`
	Name string `json:"name,omitempty"`
}

// IndexRef selects an index: ID wins; otherwise the index whose root holds
// Cwd, registering the enclosing git root on first use.
type IndexRef struct {
	ID  string `json:"id,omitempty"`
	Cwd string `json:"cwd,omitempty"`
}

// IndexProgress is the data of an index.progress event. Phase is walk, parse,
// embed, done or error.
type IndexProgress struct {
	ID      string `json:"id"`
	Phase   string `json:"phase"`
	Done    int    `json:"done"`
	Total   int    `json:"total"`
	Message string `json:"message,omitempty"`
}

// Search modes.
const (
	SearchLexical  = "lexical"
	SearchSemantic = "semantic"
)

// SearchParams runs a search.
type SearchParams struct {
	IndexRef
	Query   string `json:"query"`
	Limit   int    `json:"limit,omitempty"`
	Mode    string `json:"mode,omitempty"`
	Compact bool   `json:"compact,omitempty"`
	// Existing searches what an already registered index holds now: it never
	// registers a path and never waits for a refresh, starting one in the
	// background when files changed. Ask uses it so a question never builds
	// an index.
	Existing bool `json:"existing,omitempty"`
}

// SearchHit is one ranked chunk.
type SearchHit struct {
	Path     string  `json:"path"`
	Start    int     `json:"start"`
	End      int     `json:"end"`
	Score    float64 `json:"score"`
	Snippet  string  `json:"snippet,omitempty"`
	Symbol   string  `json:"symbol,omitempty"`
	Language string  `json:"language,omitempty"`
}

// SearchResult carries the hits; Semantic is false when vectors were not used.
type SearchResult struct {
	Index    string      `json:"index"`
	Hits     []SearchHit `json:"hits"`
	Semantic bool        `json:"semantic"`
}

// NameParams looks a symbol up by name or id.
type NameParams struct {
	IndexRef
	Name  string `json:"name"`
	Limit int    `json:"limit,omitempty"`
}

// Symbol is one definition. Paths are relative to the index root.
type Symbol struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	Signature string `json:"signature,omitempty"`
	Path      string `json:"path"`
	Start     int    `json:"start"`
	End       int    `json:"end"`
	Parent    string `json:"parent,omitempty"`
	Doc       string `json:"doc,omitempty"`
	Depth     int    `json:"depth,omitempty"`
}

// SymbolsResult lists symbols.
type SymbolsResult struct {
	Index   string   `json:"index"`
	Symbols []Symbol `json:"symbols"`
}

// DefResult is one symbol with its source. Others lists other symbols with the
// same name.
type DefResult struct {
	Index     string   `json:"index"`
	Symbol    Symbol   `json:"symbol"`
	Body      string   `json:"body"`
	Truncated bool     `json:"truncated,omitempty"`
	Others    []Symbol `json:"others,omitempty"`
}

// PathParams names a file in an index.
type PathParams struct {
	IndexRef
	Path string `json:"path"`
	All  bool   `json:"all,omitempty"`
}

// Reference is one use of a name.
type Reference struct {
	Path   string `json:"path"`
	Line   int    `json:"line"`
	Text   string `json:"text"`
	Symbol string `json:"symbol,omitempty"`
}

// ReferencesResult lists references.
type ReferencesResult struct {
	Index      string      `json:"index"`
	Name       string      `json:"name"`
	References []Reference `json:"references"`
}

// PeekParams reads lines Start..End (1-based, inclusive) of a file.
type PeekParams struct {
	IndexRef
	Path  string `json:"path"`
	Start int    `json:"start"`
	End   int    `json:"end,omitempty"`
}

// PeekResult carries the lines read.
type PeekResult struct {
	Index     string `json:"index"`
	Path      string `json:"path"`
	Start     int    `json:"start"`
	End       int    `json:"end"`
	Text      string `json:"text"`
	Truncated bool   `json:"truncated,omitempty"`
}

// Count is a named count.
type Count struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

// FileStat is a file with one number.
type FileStat struct {
	Path  string `json:"path"`
	Value int    `json:"value"`
}

// Overview maps an index.
type Overview struct {
	Index        string     `json:"index"`
	Root         string     `json:"root"`
	Files        int        `json:"files"`
	Symbols      int        `json:"symbols"`
	Chunks       int        `json:"chunks"`
	Languages    []Count    `json:"languages"`
	Entrypoints  []string   `json:"entrypoints"`
	Largest      []FileStat `json:"largest"`
	MostImported []FileStat `json:"mostImported"`
	Docs         []string   `json:"docs,omitempty"`
}

// Impact lists the files that depend on a path.
type Impact struct {
	Index      string   `json:"index"`
	Path       string   `json:"path"`
	Direct     []string `json:"direct"`
	Total      int      `json:"total"`
	All        []string `json:"all,omitempty"`
	Subsystems []Count  `json:"subsystems,omitempty"`
}

// WipParams compares the working tree with Base (changed) or HEAD (wip).
type WipParams struct {
	IndexRef
	Base string `json:"base,omitempty"`
}

// GitChange is one changed file. Status is modified, added, deleted,
// untracked, renamed or staged.
type GitChange struct {
	Path       string   `json:"path"`
	Status     string   `json:"status"`
	Indexed    bool     `json:"indexed"`
	Dependents int      `json:"dependents"`
	Markers    []string `json:"markers,omitempty"`
}

// WipResult lists changes.
type WipResult struct {
	Index   string      `json:"index"`
	Root    string      `json:"root"`
	Base    string      `json:"base,omitempty"`
	Changes []GitChange `json:"changes"`
}

// IndexSettings configures indexing.
type IndexSettings struct {
	System   bool `json:"system"`
	Semantic bool `json:"semantic"`
}

// Settings is rashin.json. Enabled is changed only by rashin on and off.
type Settings struct {
	Index IndexSettings `json:"index"`
}
