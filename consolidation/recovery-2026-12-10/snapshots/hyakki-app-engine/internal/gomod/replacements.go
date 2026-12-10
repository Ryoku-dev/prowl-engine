package gomod

import (
	"path"
	"strconv"
	"strings"
	"unicode"
)

// Replacement is a go.mod replace directive. Active must only be set after
// establishing the selected build list; a replace directive alone is not enough.
type Replacement struct {
	OldPath, OldVersion string
	NewPath, NewVersion string
	Active              bool
	BaseDir             string
	BaseKnown           bool
}

// ParseReplacements parses replacement directives, but does not validate the
// remaining go.mod syntax or determine which dependencies are selected.
func ParseReplacements(source []byte) ([]Replacement, bool) {
	var result []Replacement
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
			if tokens[0] != "replace" {
				continue
			}
			tokens = tokens[1:]
			if len(tokens) == 1 && tokens[0] == "(" {
				inBlock = true
				continue
			}
		}
		arrow := -1
		for i, token := range tokens {
			if token == "=>" {
				if arrow != -1 {
					return nil, false
				}
				arrow = i
			}
		}
		if arrow < 1 || arrow > 2 || len(tokens)-arrow-1 < 1 || len(tokens)-arrow-1 > 2 {
			return nil, false
		}
		r := Replacement{OldPath: tokens[0], NewPath: tokens[arrow+1]}
		if arrow == 2 {
			r.OldVersion = tokens[1]
		}
		if len(tokens)-arrow-1 == 2 {
			r.NewVersion = tokens[arrow+2]
		}
		if !validModulePath(r.OldPath) || r.NewPath == "" {
			return nil, false
		}
		result = append(result, r)
	}
	return result, !inBlock
}

func replacementTokens(line string) ([]string, bool) {
	var tokens []string
	for i := 0; i < len(line); {
		if unicode.IsSpace(rune(line[i])) {
			i++
			continue
		}
		if strings.HasPrefix(line[i:], "//") {
			break
		}
		start := i
		if line[i] == '"' || line[i] == '`' {
			quote := line[i]
			i++
			for i < len(line) && line[i] != quote {
				if quote == '"' && line[i] == '\\' {
					i++
				}
				i++
			}
			if i >= len(line) {
				return nil, false
			}
			i++
			value, err := strconv.Unquote(line[start:i])
			if err != nil {
				return nil, false
			}
			if i < len(line) && !unicode.IsSpace(rune(line[i])) && !strings.HasPrefix(line[i:], "//") {
				return nil, false
			}
			tokens = append(tokens, value)
			continue
		}
		for i < len(line) && !unicode.IsSpace(rune(line[i])) && !strings.HasPrefix(line[i:], "//") {
			i++
		}
		tokens = append(tokens, line[start:i])
	}
	return tokens, true
}

// ImportContext must reflect all effective module and workspace replacements.
// Complete is false if a go.work file, selected versions, or replacement source
// has not been accounted for; resolution then remains unknown.
type ImportContext struct {
	Replacements []Replacement
	Complete     bool
}

// ImportDirForCaller returns a repository directory only when the supplied
// build context proves the import maps there. False means unknown, not external.
func (modules Modules) ImportDirForCaller(callerFile, importPath string, ctx ImportContext) (string, bool) {
	if !ctx.Complete || !validPath(importPath, true) {
		return "", false
	}
	_, ok := modules.moduleDir(callerFile)
	if !ok {
		return "", false
	}
	var matched *Replacement
	for i := range ctx.Replacements {
		r := &ctx.Replacements[i]
		if importPath != r.OldPath && !strings.HasPrefix(importPath, r.OldPath+"/") {
			continue
		}
		// Inactive entries can still match a selected version unknown to us.
		if !r.Active || matched != nil {
			return "", false
		}
		matched = r
	}
	if matched != nil {
		r := matched
		if r.NewVersion != "" || !(r.NewPath == "." || r.NewPath == ".." || strings.HasPrefix(r.NewPath, "./") || strings.HasPrefix(r.NewPath, "../")) {
			return "", false
		}
		if !r.BaseKnown || r.BaseDir == "" || path.Clean(r.BaseDir) != r.BaseDir || strings.HasPrefix(r.BaseDir, "/") || r.BaseDir == ".." || strings.HasPrefix(r.BaseDir, "../") {
			return "", false
		}
		target := path.Clean(path.Join(r.BaseDir, r.NewPath))
		if target == ".." || strings.HasPrefix(target, "../") || strings.HasPrefix(target, "/") {
			return "", false
		}
		if !validModulePath(modules[target]) {
			return "", false
		}
		suffix := strings.TrimPrefix(importPath, r.OldPath)
		candidate := path.Join(target, strings.TrimPrefix(suffix, "/"))
		boundary, ok := modules.moduleDir(path.Join(candidate, "__package__.go"))
		if !ok || boundary != target {
			return "", false
		}
		return candidate, true
	}
	dir, ok := modules.ImportDir(importPath)
	if !ok || !modules.SameModule(callerFile, path.Join(dir, "__package__.go")) {
		return "", false
	}
	return dir, true
}

func (modules Modules) moduleDir(file string) (string, bool) {
	if file == "" || strings.HasPrefix(file, "/") || path.Clean(file) != file || file == ".." || strings.HasPrefix(file, "../") {
		return "", false
	}
	for dir := path.Dir(file); ; dir = path.Dir(dir) {
		if module, present := modules[dir]; present {
			return dir, validModulePath(module)
		}
		if dir == "." {
			return "", false
		}
	}
}
