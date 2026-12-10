package gomod

import (
	"regexp"
	"strings"
)

// Requirement is a go.mod require directive, including // indirect entries.
type Requirement struct {
	Path    string `json:"path"`
	Version string `json:"version"`
}

var requireVersion = regexp.MustCompile(`^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(?:-[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?(?:\+[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?$`)

func validRequireVersion(version string) bool {
	if !requireVersion.MatchString(version) {
		return false
	}
	main, _, _ := strings.Cut(version, "+")
	_, pre, found := strings.Cut(main, "-")
	if !found {
		return true
	}
	for _, component := range strings.Split(pre, ".") {
		if len(component) < 2 || component[0] != '0' {
			continue
		}
		numeric := true
		for _, c := range component {
			if c < '0' || c > '9' {
				numeric = false
				break
			}
		}
		if numeric {
			return false
		}
	}
	return true
}

// ParseRequires extracts requirements and rejects malformed or repeated entries.
// It does not validate other directives or establish the selected build list.
func ParseRequires(source []byte) ([]Requirement, bool) {
	var result []Requirement
	seen := make(map[string]bool)
	inBlock := false
	for _, line := range strings.Split(string(source), "\n") {
		tokens, ok := replacementTokens(line)
		if !ok {
			return nil, false
		}
		if len(tokens) == 0 {
			continue
		}
		if inBlock && len(tokens) == 1 && tokens[0] == ")" {
			inBlock = false
			continue
		}
		if !inBlock {
			if tokens[0] != "require" {
				continue
			}
			tokens = tokens[1:]
			if len(tokens) == 1 && tokens[0] == "(" {
				inBlock = true
				continue
			}
		}
		if len(tokens) != 2 || !validModulePath(tokens[0]) || !validRequireVersion(tokens[1]) || seen[tokens[0]] {
			return nil, false
		}
		seen[tokens[0]] = true
		result = append(result, Requirement{Path: tokens[0], Version: tokens[1]})
	}
	return result, !inBlock
}
