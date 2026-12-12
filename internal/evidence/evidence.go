// Package evidence contains shared provenance and coverage data. These values
// describe evidence; they never grant access to a source or establish its trust.
package evidence

// Source identifies a recoverable source independently of when it was fetched.
// Revision should identify an immutable revision when one is available. SHA256
// describes the content represented by the source, not its transport metadata.
// Line numbers are one-based and inclusive; zero means unspecified.
type Source struct {
	Kind      string `json:"kind"`
	URI       string `json:"uri"`
	Revision  string `json:"revision"`
	Path      string `json:"path"`
	SHA256    string `json:"sha256"`
	Trust     string `json:"trust"`
	StartLine int    `json:"start_line"`
	EndLine   int    `json:"end_line"`
}

// Coverage describes the portion of an explicitly scoped operation examined.
// Next is an opaque continuation owned by the producer, not an authorization.
// An incomplete result must not be interpreted as evidence of absence.
type Coverage struct {
	Complete bool     `json:"complete"`
	Reason   string   `json:"reason"`
	Scope    []string `json:"scope"`
	Scanned  int      `json:"scanned"`
	Matched  int      `json:"matched"`
	Skipped  int      `json:"skipped"`
	Next     string   `json:"next"`
}
