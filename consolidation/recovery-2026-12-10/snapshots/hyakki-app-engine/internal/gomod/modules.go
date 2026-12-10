// Package gomod maps repository paths to the nearest indexed Go module.
package gomod

import (
	"path"
	"strconv"
	"strings"
)

// Modules maps slash-separated repository-relative module directories to
// module paths. An empty path records a present but invalid or unreadable
// go.mod and prevents incorrectly falling back to an enclosing module.
type Modules map[string]string

// ParseModule extracts the single module directive from a go.mod file. It
// returns an empty string when the directive is missing or malformed.
func ParseModule(source []byte) string {
	found, module := false, ""
	for _, line := range strings.Split(string(source), "\n") {
		line = strings.TrimSpace(line)
		if line == "module" {
			return ""
		}
		if !strings.HasPrefix(line, "module") {
			continue
		}
		rest := line[len("module"):]
		if rest[0] != ' ' && rest[0] != '\t' {
			continue
		}
		if found {
			return ""
		}
		found = true
		rest = strings.TrimSpace(rest)
		if strings.HasPrefix(rest, "\"") || strings.HasPrefix(rest, "`") {
			quote := rest[0]
			end := -1
			escaped := false
			for i := 1; i < len(rest); i++ {
				if quote == '"' && !escaped && rest[i] == '\\' {
					escaped = true
					continue
				}
				if !escaped && rest[i] == quote {
					end = i
					break
				}
				escaped = false
			}
			if end < 0 {
				return ""
			}
			suffix := strings.TrimSpace(rest[end+1:])
			if suffix != "" && !strings.HasPrefix(suffix, "//") {
				return ""
			}
			value, err := strconv.Unquote(rest[:end+1])
			if err != nil {
				return ""
			}
			module = value
		} else {
			if i := strings.Index(rest, "//"); i >= 0 {
				rest = rest[:i]
			}
			module = strings.TrimSpace(rest)
		}
		if !validModulePath(module) {
			return ""
		}
	}
	if !found {
		return ""
	}
	return module
}

func validModulePath(module string) bool {
	return validPath(module, true)
}

func validPath(module string, allowPlus bool) bool {
	if module == "" || strings.HasPrefix(module, "/") || strings.HasSuffix(module, "/") {
		return false
	}
	for _, part := range strings.Split(module, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
		for _, r := range part {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("-._~", r) || allowPlus && r == '+') {
				return false
			}
		}
	}
	return true
}

// PackageImportPath returns the module-derived import path for a file. A
// present invalid module is a boundary even when an ancestor module is valid.
func (modules Modules) PackageImportPath(file string) (string, bool) {
	if file == "" || strings.HasPrefix(file, "/") || path.Clean(file) != file || file == ".." || strings.HasPrefix(file, "../") {
		return "", false
	}
	dir := path.Dir(file)
	for parent := dir; ; parent = path.Dir(parent) {
		if module, present := modules[parent]; present {
			if !validModulePath(module) {
				return "", false
			}
			if parent == dir {
				return module, true
			}
			suffix := dir
			if parent != "." {
				suffix = strings.TrimPrefix(dir, parent+"/")
			}
			return module + "/" + suffix, true
		}
		if parent == "." {
			break
		}
	}
	return "", false
}

// ImportDir returns a repository-relative directory only when exactly one
// indexed module maps the import path to a package inside its own boundary.
func (modules Modules) ImportDir(importPath string) (string, bool) {
	if !validPath(importPath, true) {
		return "", false
	}
	result := ""
	found := false
	for dir, module := range modules {
		if !validModulePath(module) {
			continue
		}
		var suffix string
		if importPath != module {
			var ok bool
			suffix, ok = strings.CutPrefix(importPath, module+"/")
			if !ok {
				continue
			}
		}
		candidate := dir
		if suffix != "" {
			candidate = path.Join(dir, suffix)
		}
		if candidate == "" || path.Clean(candidate) != candidate || strings.HasPrefix(candidate, "/") || candidate == ".." || strings.HasPrefix(candidate, "../") {
			continue
		}
		mapped, ok := modules.PackageImportPath(path.Join(candidate, "__package__.go"))
		if !ok || mapped != importPath {
			continue
		}
		if found && result != candidate {
			return "", false
		}
		result, found = candidate, true
	}
	return result, found
}

// SameModule reports whether two repository-relative files have the same valid
// nearest module boundary. Equal module names at different roots are distinct.
func (modules Modules) SameModule(a, b string) bool {
	boundary := func(file string) (string, bool) {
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
	left, ok := boundary(a)
	if !ok {
		return false
	}
	right, ok := boundary(b)
	return ok && left == right
}
