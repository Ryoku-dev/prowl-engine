// Package cppcommands reads Clang compilation databases.
package cppcommands

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"

	"github.com/neur0map/prowl/internal/boundedio"
)

const maxDatabaseSize = 16 << 20

type entry struct {
	Directory string   `json:"directory"`
	File      string   `json:"file"`
	Arguments []string `json:"arguments"`
	Command   string   `json:"command"`
}

type Search struct {
	Quote, User, System []string
	Valid               bool
	ResponseFiles       []string
	Macros              map[string]string
	Undefines           map[string]bool
	MacroUnsafe         bool
	MacroUnsafeOther    bool
	KnownSystem         bool
	Forced              []ForcedInclude
}

type ForcedInclude struct{ Path, Directory string }
type Database map[string][]Search

// StatCandidate keeps project-relative probes bound to the indexed directory.
// External search paths remain observable as shadowing candidates.
func StatCandidate(root string, r *os.Root, candidate string) (os.FileInfo, error) {
	rel, err := filepath.Rel(root, candidate)
	if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel) {
		return r.Stat(rel)
	}
	return os.Stat(candidate)
}

// Read selects a root database when present. Otherwise it combines databases
// from conventional build directories, retaining conflicting configurations so
// resolution can reject ambiguous results. Discovery ignores indexing excludes.
func Read(root string) ([]byte, error) {
	r, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	return ReadRoot(r)
}

// ReadRoot reads the compilation database through an already pinned project root.
func ReadRoot(r *os.Root) ([]byte, error) {
	read := func(name string) ([]byte, bool, error) {
		f, err := r.Open(name)
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
			return nil, false, nil
		}
		if err != nil {
			return nil, false, err
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil {
			return nil, false, err
		}
		if !info.Mode().IsRegular() || info.Size() > maxDatabaseSize {
			return []byte("!invalid"), true, nil
		}
		b, err := io.ReadAll(io.LimitReader(f, maxDatabaseSize+1))
		if err != nil {
			return nil, false, err
		}
		if len(b) > maxDatabaseSize {
			return []byte("!invalid"), true, nil
		}
		return b, true, nil
	}
	data, found, err := read("compile_commands.json")
	if err != nil || found {
		return data, err
	}
	// Only scan conventional output directories, not arbitrary user trees.
	list := func(name string) ([]os.DirEntry, error) {
		f, err := r.Open(name)
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		defer f.Close()
		entries, err := f.ReadDir(-1)
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, err
		}
		return entries, nil
	}
	entries, err := list(".")
	if err != nil {
		return nil, err
	}
	var dirs []string
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() && (name == "out" || name == "build" || strings.HasPrefix(name, "build-") || strings.HasPrefix(name, "cmake-build-")) {
			dirs = append(dirs, name)
		}
	}
	// CMake presets and IDEs commonly use out/build/<configuration>.
	if out, err := list("out/build"); err != nil {
		return nil, err
	} else {
		dirs = append(dirs, "out/build")
		for _, e := range out {
			if e.IsDir() {
				dirs = append(dirs, filepath.Join("out/build", e.Name()))
			}
		}
	}
	sort.Strings(dirs)
	var all []json.RawMessage
	var raw [][]byte
	for _, dir := range dirs {
		b, exists, err := read(filepath.Join(dir, "compile_commands.json"))
		if err != nil {
			return nil, err
		}
		if !exists {
			continue
		}
		raw = append(raw, b)
		var records []json.RawMessage
		if err := json.Unmarshal(b, &records); err != nil || records == nil {
			// Keep all invalid inputs in the fingerprint while preventing guesses.
			invalid := []byte("!invalid-databases\x00")
			for _, item := range raw {
				invalid = append(invalid, item...)
				invalid = append(invalid, 0)
			}
			return invalid, nil
		}
		all = append(all, records...)
	}
	if len(raw) == 0 {
		return nil, nil
	}
	if all == nil {
		all = []json.RawMessage{}
	}
	return json.Marshal(all)
}

// Parse keeps each compilation separately. A source with conflicting or
// unsupported commands must not be assigned a guessed include target.
func Parse(root string, b []byte) Database {
	r, err := os.OpenRoot(root)
	if err != nil {
		return nil
	}
	defer r.Close()
	return ParseRoot(root, r, b)
}

// ParseRoot resolves response files through the same pinned root as the database.
func ParseRoot(root string, rootDir *os.Root, b []byte) Database {
	var entries []entry
	if len(b) == 0 || json.Unmarshal(b, &entries) != nil {
		return nil
	}
	result := make(Database)
	root, err := filepath.Abs(root)
	if err != nil {
		return nil
	}
	root = filepath.Clean(root)
	for _, e := range entries {
		if !filepath.IsAbs(e.Directory) || e.File == "" {
			continue
		}
		file := e.File
		if !filepath.IsAbs(file) {
			file = filepath.Join(e.Directory, file)
		}
		rel, err := filepath.Rel(root, file)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			continue
		}
		args := e.Arguments
		if args == nil && e.Command != "" {
			var ok bool
			args, ok = splitWords(e.Command, true)
			if !ok {
				result[filepath.ToSlash(rel)] = append(result[filepath.ToSlash(rel)], Search{})
				continue
			}
		}
		result[filepath.ToSlash(rel)] = append(result[filepath.ToSlash(rel)], parseArgumentsRooted(root, rootDir, e.Directory, args))
	}
	return result
}

var supportedDriver = regexp.MustCompile(`(?:^|-)(?:gcc|g\+\+|clang|clang\+\+)(?:-[0-9][0-9.]*)?$`)

func parseArguments(dir string, args []string) Search {
	root, err := filepath.Abs(dir)
	if err != nil {
		return Search{}
	}
	rootDir, err := os.OpenRoot(root)
	if err != nil {
		return Search{}
	}
	defer rootDir.Close()
	return parseArgumentsRooted(root, rootDir, dir, args)
}

func parseArgumentsRooted(root string, rootDir *os.Root, dir string, args []string) Search {
	cleanEnv := false
	if len(args) >= 3 && (args[0] == "/usr/bin/env" || args[0] == "/bin/env") && (args[1] == "-i" || args[1] == "--ignore-environment") {
		cleanEnv = true
		args = args[2:]
	}
	s := Search{Valid: len(args) > 0 && supportedDriver.MatchString(filepath.Base(args[0]))}
	if !s.Valid {
		return s
	}
	expanded, dependencies, ok := expandResponses(root, rootDir, dir, args[1:], nil, 0, new(int))
	s.ResponseFiles = dependencies
	if !ok {
		s.Valid = false
		return s
	}
	args = append([]string{args[0]}, expanded...)
	unknownOption := false
	for i := 1; i < len(args); i++ {
		a := args[i]
		previousUnknown := unknownOption
		unknownOption = false
		var value string
		var target *[]string
		switch {
		case a == "-o" || a == "-MF" || a == "-MT" || a == "-MQ" || a == "-x" || a == "-target" || a == "--target" || a == "-arch" || a == "-Xassembler" || a == "-Xlinker" || a == "-mllvm" || a == "-Xcuda-ptxas":
			if i+1 >= len(args) {
				s.Valid = false
				return s
			}
			i++
		case a == "-nostdinc":
			if cleanEnv && !previousUnknown {
				s.KnownSystem = true
			}
		case a == "-D" || a == "-U" || strings.HasPrefix(a, "-D") || strings.HasPrefix(a, "-U"):
			flag := a[:2]
			value := a[2:]
			if value == "" {
				if i+1 >= len(args) {
					s.Valid = false
					return s
				}
				i++
				value = args[i]
			}
			name, replacement, hasValue := strings.Cut(value, "=")
			if !macroName.MatchString(name) || (flag == "-U" && hasValue) {
				s.Valid = false
				return s
			}
			if s.Macros == nil {
				s.Macros = make(map[string]string)
			}
			if flag == "-U" {
				delete(s.Macros, name)
				if s.Undefines == nil {
					s.Undefines = make(map[string]bool)
				}
				s.Undefines[name] = true
			} else {
				delete(s.Undefines, name)
				if !hasValue {
					replacement = "1"
				}
				if macroReplacementUnsafe(replacement) {
					s.MacroUnsafe = true
					s.MacroUnsafeOther = true
				}
				s.Macros[name] = replacement
			}
		case a == "-include" || a == "-imacros":
			if i+1 >= len(args) {
				s.Valid = false
				return s
			}
			i++
			s.Forced = append(s.Forced, ForcedInclude{Path: args[i], Directory: dir})
			s.MacroUnsafe = true
		case a == "-include-pch":
			if i+1 >= len(args) {
				s.Valid = false
				return s
			}
			i++
			s.MacroUnsafe = true
			s.MacroUnsafeOther = true
		case strings.HasPrefix(a, "-include-pch"):
			s.MacroUnsafe = true
			s.MacroUnsafeOther = true
		case strings.HasPrefix(a, "-include") || strings.HasPrefix(a, "-imacros"):
			path := strings.TrimPrefix(a, "-include")
			if strings.HasPrefix(a, "-imacros") {
				path = strings.TrimPrefix(a, "-imacros")
			}
			s.Forced = append(s.Forced, ForcedInclude{Path: path, Directory: dir})
			s.MacroUnsafe = true
		case strings.HasPrefix(a, "-isystem-after"):
			s.Valid = false
			return s
		case a == "-I" || a == "-iquote" || a == "-isystem":
			if i+1 >= len(args) {
				s.Valid = false
				return s
			}
			i++
			value = args[i]
			switch a {
			case "-I":
				target = &s.User
			case "-iquote":
				target = &s.Quote
			default:
				target = &s.System
			}
		case strings.HasPrefix(a, "-I"):
			value = strings.TrimPrefix(a, "-I")
			target = &s.User
		case strings.HasPrefix(a, "-iquote"):
			value = strings.TrimPrefix(a, "-iquote")
			target = &s.Quote
		case strings.HasPrefix(a, "-isystem"):
			value = strings.TrimPrefix(a, "-isystem")
			target = &s.System
		case a == "--" || a == "-Xclang" || a == "-Xpreprocessor" || strings.HasPrefix(a, "-Wp,") || strings.HasPrefix(a, "@") || strings.HasPrefix(a, "--sysroot") || strings.HasPrefix(a, "-isysroot") || strings.HasPrefix(a, "-idirafter") || strings.HasPrefix(a, "-iprefix") || strings.HasPrefix(a, "-iwithprefix") || strings.HasPrefix(a, "-iframework") || strings.HasPrefix(a, "-F"):
			s.Valid = false
			return s
		default:
			unknownOption = strings.HasPrefix(a, "-")
		}
		if target != nil {
			if value == "" || value == "-" || strings.HasPrefix(value, "=") || strings.HasPrefix(value, "$SYSROOT") {
				s.Valid = false
				return s
			}
			if !filepath.IsAbs(value) {
				value = filepath.Join(dir, value)
			}
			*target = append(*target, filepath.Clean(value))
		}
	}

	// GCC and Clang ignore a user include entry that also appears as a
	// system directory. It is searched in its system position instead.
	users := s.User[:0]
	for _, user := range s.User {
		duplicate := false
		for _, system := range s.System {
			if sameDirectory(user, system) {
				duplicate = true
				break
			}
		}
		if !duplicate {
			users = append(users, user)
		}
	}
	s.User = users
	return s
}

func macroReplacementUnsafe(value string) bool {
	value = strings.ReplaceAll(value, "??/", "\\")
	value = strings.ReplaceAll(value, "\\\r\n", "")
	value = strings.ReplaceAll(value, "\\\n", "")
	return strings.Contains(value, "_Pragma") || strings.Contains(value, "__pragma") || strings.Contains(value, "##") || strings.Contains(value, "%:%:")
}

var macroName = regexp.MustCompile(`^[A-Za-z_][A-Za-z_0-9]*$`)

// HeaderMacro expands simple object-like command-line macros into a literal
// header name. Unsupported replacement text and cycles remain unresolved.
func (s Search) HeaderMacro(name string) (string, bool, bool) {
	return s.headerMacro(name, nil)
}

func (s Search) headerMacro(name string, changed map[string]bool) (string, bool, bool) {
	if !s.Valid || s.MacroUnsafe {
		return "", false, false
	}
	seen := make(map[string]bool)
	for len(seen) < 128 {
		if seen[name] || changed[name] {
			return "", false, false
		}
		seen[name] = true
		value, ok := s.Macros[name]
		if !ok {
			return "", false, false
		}
		value = strings.TrimSpace(value)
		if len(value) > 2 && value[0] == '"' && value[len(value)-1] == '"' && !strings.ContainsAny(value[1:len(value)-1], "\\\"\n\r") {
			return value[1 : len(value)-1], false, true
		}
		if len(value) > 2 && value[0] == '<' && value[len(value)-1] == '>' && !strings.ContainsAny(value[1:len(value)-1], "<>\n\r") {
			return value[1 : len(value)-1], true, true
		}
		if !macroName.MatchString(value) {
			return "", false, false
		}
		name = value
	}
	return "", false, false
}

// DirectHeaderMacro checks every alias against names changed by source
// directives before expanding the original command-line definitions.
func (s Search) DirectHeaderMacro(reference string) (string, bool, bool) {
	name, suffix, ok := strings.Cut(reference, "|")
	suffix, _, _ = strings.Cut(suffix, "|")
	if !ok || !macroName.MatchString(name) {
		return "", false, false
	}
	changed := make(map[string]bool)
	for _, part := range strings.Split(suffix, ",") {
		if part == "" {
			continue
		}
		if !macroName.MatchString(part) {
			return "", false, false
		}
		changed[part] = true
	}
	return s.headerMacro(name, changed)
}

// PriorInclude describes a literal include preceding a compiler macro use.
type PriorInclude struct {
	Path   string
	System bool
}

func EncodePriorIncludes(includes []PriorInclude) string {
	b, _ := json.Marshal(includes)
	return base64.RawURLEncoding.EncodeToString(b)
}

// PriorIncludesSafe only accepts project files with no syntax capable of
// introducing preprocessing directives or importing macro state.
func PriorIncludesSafe(root, source, reference string, cmd Search, indexed func(string) bool) bool {
	if len(strings.Split(reference, "|")) < 3 {
		return true
	}
	r, err := os.OpenRoot(root)
	if err != nil {
		return false
	}
	defer r.Close()
	return PriorIncludesSafeRoot(root, r, source, reference, cmd, indexed)
}

// PriorIncludesSafeRoot resolves project files through the caller's pinned root.
func PriorIncludesSafeRoot(root string, r *os.Root, source, reference string, cmd Search, indexed func(string) bool) bool {
	parts := strings.Split(reference, "|")
	if len(parts) < 3 {
		return true
	}
	if len(parts) != 3 {
		return false
	}
	data, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return false
	}
	var includes []PriorInclude
	if json.Unmarshal(data, &includes) != nil {
		return false
	}
	for _, inc := range includes {
		found := false
		for _, candidate := range CandidatePaths(root, source, inc.Path, inc.System, cmd) {
			info, err := StatCandidate(root, r, candidate)
			if os.IsNotExist(err) {
				continue
			}
			if err != nil || !info.Mode().IsRegular() {
				return false
			}
			rel, err := filepath.Rel(root, candidate)
			if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || !indexed(filepath.ToSlash(rel)) {
				return false
			}
			f, err := r.Open(rel)
			if err != nil {
				return false
			}
			body, err := io.ReadAll(io.LimitReader(f, (1<<20)+1))
			_ = f.Close()
			if err != nil || len(body) > 1<<20 {
				return false
			}
			text := string(body)
			if !macroNeutral(text) {
				return false
			}
			found = true
			break
		}
		if !found {
			return false
		}
	}
	return true
}

func macroNeutral(text string) bool {
	return !strings.ContainsAny(text, "#") && !strings.Contains(text, "%:") && !strings.Contains(text, "??=") && !strings.Contains(text, "??/") && !strings.Contains(text, "\\\n") && !strings.Contains(text, "\\\r\n") && !strings.Contains(text, "_Pragma") && !strings.Contains(text, "__pragma") && !strings.Contains(text, "import")
}

// WithNeutralForcedMacros permits command-line macro expansion only when all
// forced headers are indexed and contain no macro-modifying syntax.
func WithNeutralForcedMacros(root string, cmd Search, indexed func(string) bool) Search {
	if !cmd.MacroUnsafe || cmd.MacroUnsafeOther || len(cmd.Forced) == 0 {
		return cmd
	}
	r, err := os.OpenRoot(root)
	if err != nil {
		return cmd
	}
	defer r.Close()
	return WithNeutralForcedMacrosRoot(root, r, cmd, indexed)
}

// WithNeutralForcedMacrosRoot resolves project files through the caller's pinned root.
func WithNeutralForcedMacrosRoot(root string, r *os.Root, cmd Search, indexed func(string) bool) Search {
	if !cmd.MacroUnsafe || cmd.MacroUnsafeOther || len(cmd.Forced) == 0 {
		return cmd
	}
	for _, forced := range cmd.Forced {
		found := false
		for _, candidate := range ForcedPaths(forced, cmd) {
			info, err := StatCandidate(root, r, candidate)
			if os.IsNotExist(err) {
				continue
			}
			if err != nil || !info.Mode().IsRegular() {
				return cmd
			}
			rel, err := filepath.Rel(root, candidate)
			if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || !indexed(filepath.ToSlash(rel)) {
				return cmd
			}
			f, err := r.Open(rel)
			if err != nil {
				return cmd
			}
			body, err := io.ReadAll(io.LimitReader(f, (1<<20)+1))
			_ = f.Close()
			if err != nil || len(body) > 1<<20 {
				return cmd
			}
			text := string(body)
			if !macroNeutral(text) {
				return cmd
			}
			found = true
			break
		}
		if !found {
			return cmd
		}
	}
	cmd.MacroUnsafe = false
	return cmd
}

// CandidatePaths returns compiler-search candidates whose existence can affect
// a project-local resolution. Paths are ordered exactly as resolution uses them.
func CandidatePaths(root, source, raw string, system bool, s Search) []string {
	raw = strings.Trim(strings.TrimSpace(raw), `"'`)
	if !s.Valid || raw == "" || filepath.IsAbs(raw) {
		return nil
	}
	var dirs []string
	if !system {
		dirs = append(dirs, filepath.Join(root, filepath.Dir(filepath.FromSlash(source))))
		dirs = append(dirs, s.Quote...)
	}
	dirs = append(dirs, s.User...)
	if s.KnownSystem {
		dirs = append(dirs, s.System...)
	}
	paths := make([]string, 0, len(dirs))
	for _, dir := range dirs {
		paths = append(paths, filepath.Clean(filepath.Join(dir, filepath.FromSlash(raw))))
	}
	return paths
}

func sameDirectory(a, b string) bool {
	if a == b {
		return true
	}
	ai, ae := os.Stat(a)
	bi, be := os.Stat(b)
	return ae == nil && be == nil && os.SameFile(ai, bi)
}

// splitWords accepts the quoting forms used in compilation databases and
// response files without executing a shell or performing expansions.
func splitWords(input string, command bool) ([]string, bool) {
	var out []string
	var word strings.Builder
	var quote byte
	started := false
	for i := 0; i < len(input); i++ {
		c := input[i]
		if quote == '\'' {
			if c == '\'' {
				quote = 0
			} else {
				word.WriteByte(c)
			}
			continue
		}
		if c == '\\' {
			if i+1 == len(input) {
				return nil, false
			}
			i++
			if command && (input[i] == '\n' || input[i] == '\r') {
				return nil, false
			}
			if quote == '"' && command && !strings.ContainsRune("\\\"$`", rune(input[i])) {
				word.WriteByte('\\')
			}
			word.WriteByte(input[i])
			started = true
			continue
		}
		if quote == '"' {
			if c == '"' {
				quote = 0
				continue
			}
			if command && (c == '$' || c == '`') {
				return nil, false
			}
			word.WriteByte(c)
			continue
		}
		if c == '\'' || c == '"' {
			quote = c
			started = true
			continue
		}
		if command && (c == '\n' || c == '\r') {
			return nil, false
		}
		if c == ' ' || c == '\t' || c == '\r' || c == '\n' {
			if started {
				out = append(out, word.String())
				word.Reset()
				started = false
			}
			continue
		}
		if command && strings.ContainsRune("$`;|&<>()*?[]~#", rune(c)) {
			return nil, false
		}
		word.WriteByte(c)
		started = true
	}
	if quote != 0 {
		return nil, false
	}
	if started {
		out = append(out, word.String())
	}
	return out, true
}

const maxResponseBytes = 1 << 20

// expandResponses tracks even missing and malformed files, so making one
// usable invalidates the index. GCC and Clang interpret relative response paths
// against the compilation working directory, including nested references.
func expandResponses(root string, rootDir *os.Root, dir string, args []string, stack map[string]bool, depth int, total *int) ([]string, []string, bool) {
	if depth > 8 {
		return nil, nil, false
	}
	if stack == nil {
		stack = make(map[string]bool)
	}
	var out, deps []string
	for _, a := range args {
		if !strings.HasPrefix(a, "@") {
			out = append(out, a)
			continue
		}
		path := strings.TrimPrefix(a, "@")
		if path == "" {
			return nil, deps, false
		}
		if !filepath.IsAbs(path) {
			path = filepath.Join(dir, path)
		}
		path = filepath.Clean(path)
		if stack[path] {
			return nil, deps, false
		}
		rel, err := filepath.Rel(root, path)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
			deps = append(deps, path+"\x00outside project")
			return nil, deps, false
		}
		f, err := boundedio.OpenRegular(rootDir, rel)
		if err != nil {
			deps = append(deps, path+"\x00"+err.Error())
			return nil, deps, false
		}
		b, err := io.ReadAll(io.LimitReader(f, maxResponseBytes+1))
		_ = f.Close()
		if err != nil {
			deps = append(deps, path+"\x00"+err.Error())
			return nil, deps, false
		}
		deps = append(deps, fmt.Sprintf("%s\x00%x", path, sha256.Sum256(b)))
		*total += len(b)
		if *total > maxResponseBytes {
			return nil, deps, false
		}
		words, ok := splitWords(string(b), false)
		if !ok {
			return nil, deps, false
		}
		stack[path] = true
		expanded, nested, ok := expandResponses(root, rootDir, dir, words, stack, depth+1, total)
		delete(stack, path)
		deps = append(deps, nested...)
		if !ok {
			return nil, deps, false
		}
		out = append(out, expanded...)
	}
	return out, deps, true
}

// ForcedPaths models the working-directory-first lookup used by -include and -imacros.
func ForcedPaths(f ForcedInclude, s Search) []string {
	if !s.Valid || f.Path == "" {
		return nil
	}
	if filepath.IsAbs(f.Path) {
		return []string{filepath.Clean(f.Path)}
	}
	dirs := append([]string{f.Directory}, s.Quote...)
	dirs = append(dirs, s.User...)
	if s.KnownSystem {
		dirs = append(dirs, s.System...)
	}
	result := make([]string, 0, len(dirs))
	for _, dir := range dirs {
		result = append(result, filepath.Join(dir, f.Path))
	}
	return result
}
