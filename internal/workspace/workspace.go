// Package workspace discovers projects and manages their private central state.
package workspace

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/neur0map/prowl/internal/boundedio"
	"github.com/neur0map/prowl/internal/config"
)

const Dir = ".prowl"

var ErrNotFound = errors.New("no recognized project found (use 'prowl init' or explicit attach)")
var ErrExcluded = errors.New("project is excluded by its privacy policy")
var ErrIdentityConflict = errors.New("workspace identity conflicts with an existing project or live copy")

// Workspace separates canonical user settings from per-worktree derived state.
type Workspace struct {
	Root         string
	Path         string
	Derived      string
	DB           string
	Knowledge    string
	Proposals    string
	Cache        string
	Logs         string
	ProjectID    string
	WorktreeID   string
	Memory       string
	LegacyPath   string
	LegacyDB     string
	LegacyScopes []string
	LegacyRoots  []string
}

func at(root string) *Workspace {
	d := filepath.Join(root, Dir)
	return atPaths(root, d, d)
}

func atPaths(root, shared, derived string) *Workspace {
	return &Workspace{Root: root, Path: shared, Derived: derived,
		DB: filepath.Join(derived, "index.db"), Knowledge: filepath.Join(shared, "knowledge"),
		Proposals: filepath.Join(shared, "proposals"), Cache: filepath.Join(derived, "cache"), Logs: filepath.Join(derived, "logs")}
}

// Create is explicit local initialization. Automatic discovery never calls it.
func Create(root string) (*Workspace, error) {
	if err := os.MkdirAll(root, 0o755); err != nil {
		return nil, err
	}
	actual, err := canonicalDirectory(root)
	if err != nil {
		return nil, err
	}
	source, err := os.OpenRoot(actual)
	if err != nil {
		return nil, err
	}
	defer source.Close()
	for _, path := range []string{Dir, filepath.Join(Dir, "logs")} {
		info, err := source.Lstat(path)
		if err == nil && !info.IsDir() {
			return nil, boundedio.ErrNotDirectory
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}
	w := at(actual)
	if err := source.MkdirAll(filepath.Join(Dir, "logs"), 0o755); err != nil {
		return nil, err
	}
	return w, nil
}

// ResolveContext performs discovery and claims managed state synchronously. No
// background mutation can outlive the caller's cancellation.
func ResolveContext(ctx context.Context, start string) (*Workspace, error) {
	d, err := discover(ctx, start, false)
	if err != nil {
		return nil, err
	}
	return claim(ctx, d, false, true)
}

func Resolve(start string) (*Workspace, error) { return ResolveContext(context.Background(), start) }

// LocateContext claims identity without opening or snapshotting an index. Boot
// and memory-only consumers use this; DB consumers use ResolveContext or
// EnsureDerivedContext before opening the managed index.
func LocateContext(ctx context.Context, start string) (*Workspace, error) {
	d, err := discover(ctx, start, false)
	if err != nil {
		return nil, err
	}
	return claim(ctx, d, false, false)
}

// AttachContext explicitly attaches an otherwise markerless directory, without
// creating project-local files or indexing source.
func AttachContext(ctx context.Context, root string) (*Workspace, error) {
	d, err := discover(ctx, root, true)
	if err != nil {
		return nil, err
	}
	return claim(ctx, d, true, true)
}

type discovery struct {
	root, input, rootKey, repoKey, adminKey string
	legacy, legacyDB                        string
}

func canonicalDirectory(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	abs, err = filepath.EvalSymlinks(abs)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", boundedio.ErrNotDirectory
	}
	return filepath.Clean(abs), nil
}

func discover(ctx context.Context, start string, explicit bool) (discovery, error) {
	var d discovery
	if err := ctx.Err(); err != nil {
		return d, err
	}
	input, err := filepath.Abs(start)
	if err != nil {
		return d, err
	}
	dir, err := canonicalDirectory(input)
	if err != nil {
		return d, err
	}
	manifestRoot := ""
	for {
		if err := ctx.Err(); err != nil {
			return d, err
		}
		// Canonical explicit state is authoritative, including nested projects.
		legacy := filepath.Join(dir, Dir)
		state, stateErr := os.Lstat(legacy)
		if stateErr == nil {
			if !state.IsDir() {
				return d, ErrNotFound
			}
			if _, err := config.LoadContext(ctx, legacy); err != nil {
				return d, fmt.Errorf("load project config: %w", err)
			}
			common, admin, valid, _ := gitPaths(dir)
			if !valid {
				common, admin = "", ""
			}
			return discovered(dir, input, legacy, filepath.Join(legacy, "index.db"), common, admin)
		}
		if !errors.Is(stateErr, os.ErrNotExist) {
			return d, stateErr
		}
		common, admin, valid, boundary := gitPaths(dir)
		if boundary {
			if !valid {
				return d, ErrNotFound
			}
			if forbiddenAutomaticRoot(dir) && !explicit {
				return d, ErrNotFound
			}
			shared, oldDB := "", ""
			if admin != common {
				candidate := filepath.Join(filepath.Dir(common), Dir)
				if info, err := os.Lstat(candidate); err == nil {
					if !info.IsDir() {
						return d, ErrNotFound
					}
					if _, err := config.LoadContext(ctx, candidate); err != nil {
						return d, fmt.Errorf("load project config: %w", err)
					}
					shared = candidate
				}
				oldDB = filepath.Join(admin, "prowl", "index.db")
			}
			return discovered(dir, input, shared, oldDB, common, admin)
		}
		if bareRepositoryBoundary(dir) {
			return d, ErrNotFound
		}
		if explicit {
			return discovered(dir, input, "", "", "", "")
		}
		if manifestRoot == "" && recognizedProject(dir) && !forbiddenAutomaticRoot(dir) {
			manifestRoot = dir
		}
		// An explicit attachment remains discoverable without a source marker.
		if attached, err := attachedDiscovery(ctx, dir, input); err != nil || attached.root != "" {
			return attached, err
		}
		parent := filepath.Dir(dir)
		if parent == dir || forbiddenAutomaticRoot(dir) {
			if manifestRoot != "" {
				return discovered(manifestRoot, input, "", "", "", "")
			}
			return d, ErrNotFound
		}
		dir = parent
	}
}

func discovered(root, input, legacy, oldDB, common, admin string) (discovery, error) {
	d := discovery{root: root, input: input, legacy: legacy, legacyDB: oldDB}
	var err error
	d.rootKey, err = directoryIdentity(root)
	if err != nil {
		return d, err
	}
	d.repoKey, d.adminKey = d.rootKey, d.rootKey
	if common != "" {
		d.repoKey, err = directoryIdentity(common)
		if err != nil {
			return d, err
		}
		d.adminKey, err = directoryIdentity(admin)
	}
	return d, err
}

func recognizedProject(dir string) bool {
	for _, name := range []string{"go.mod", "package.json", "Cargo.toml", "pyproject.toml", "Gemfile", "pom.xml", "build.gradle", "build.gradle.kts", "CMakeLists.txt", "mix.exs", "composer.json"} {
		if info, err := os.Lstat(filepath.Join(dir, name)); err == nil && info.Mode().IsRegular() {
			return true
		}
	}
	return false
}

func forbiddenAutomaticRoot(dir string) bool {
	if filepath.Dir(dir) == dir {
		return true
	}
	if home, err := os.UserHomeDir(); err == nil {
		if canonical, err := canonicalDirectory(home); err == nil && canonical == dir {
			return true
		}
	}
	if home, err := BrainHome(); err == nil {
		if relative, err := filepath.Rel(home, dir); err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
			return true
		}
	}
	return mountRoot(dir)
}

const maxGitMetadataBytes int64 = 4096

// gitPaths accepts ordinary repositories and only validated linked worktrees.
// Every malformed, symlinked or unsupported marker remains an ascent boundary.
func gitPaths(root string) (common, admin string, valid, boundary bool) {
	rootFS, err := os.OpenRoot(root)
	if err != nil {
		return "", "", false, true
	}
	defer rootFS.Close()
	info, err := rootFS.Lstat(".git")
	if errors.Is(err, os.ErrNotExist) {
		return "", "", false, false
	}
	if err != nil {
		return "", "", false, true
	}
	if info.IsDir() {
		common = filepath.Join(root, ".git")
		return common, common, validCommon(rootFS, ".git"), true
	}
	if !info.Mode().IsRegular() {
		return "", "", false, true
	}
	gitDir, ok := readGitPath(rootFS, ".git", root, "gitdir: ")
	if !ok {
		return "", "", false, true
	}
	worktreesDir := filepath.Dir(gitDir)
	adminName := filepath.Base(gitDir)
	common = filepath.Dir(worktreesDir)
	if filepath.Base(worktreesDir) != "worktrees" || filepath.Base(common) != ".git" || adminName == "." {
		return "", "", false, true
	}
	primaryFS, err := os.OpenRoot(filepath.Dir(common))
	if err != nil {
		return "", "", false, true
	}
	defer primaryFS.Close()
	if !validCommon(primaryFS, ".git") {
		return "", "", false, true
	}
	for _, path := range []string{".git/worktrees", filepath.Join(".git", "worktrees", adminName)} {
		if info, err := primaryFS.Lstat(path); err != nil || !info.IsDir() {
			return "", "", false, true
		}
	}
	adminRel := filepath.Join(".git", "worktrees", adminName)
	resolved, ok := readGitPath(primaryFS, filepath.Join(adminRel, "commondir"), gitDir, "")
	if !ok || !samePath(resolved, common) {
		return "", "", false, true
	}
	backlink, ok := readGitPath(primaryFS, filepath.Join(adminRel, "gitdir"), gitDir, "")
	if !ok || !samePath(backlink, filepath.Join(root, ".git")) {
		return "", "", false, true
	}
	if value, ok := readGitValue(primaryFS, filepath.Join(adminRel, "HEAD"), ""); !ok || !validGitHead(value) {
		return "", "", false, true
	}
	return common, gitDir, true, true
}

func validCommon(root *os.Root, path string) bool {
	for _, name := range []string{"", "objects", "refs"} {
		if info, err := root.Lstat(filepath.Join(path, name)); err != nil || !info.IsDir() {
			return false
		}
	}
	headValue, head := readGitValue(root, filepath.Join(path, "HEAD"), "")
	if !head || !validGitHead(headValue) {
		return false
	}
	file, err := boundedio.OpenRegularNoFollow(root, filepath.Join(path, "config"))
	if err != nil {
		return false
	}
	defer file.Close()
	data, err := boundedio.ReadAllContext(context.Background(), file, config.MaxConfigBytes)
	return head && err == nil && len(data) != 0 && bytes.IndexByte(data, 0) < 0
}

func validGitHead(value string) bool {
	if strings.HasPrefix(value, "ref: refs/") {
		ref := strings.TrimPrefix(value, "ref: ")
		return !strings.Contains(ref, "..") && !strings.ContainsAny(ref, " \t\\")
	}
	if len(value) != 40 && len(value) != 64 {
		return false
	}
	for _, c := range value {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			return false
		}
	}
	return true
}

func readGitPath(root *os.Root, name, relativeTo, prefix string) (string, bool) {
	value, ok := readGitValue(root, name, prefix)
	if !ok {
		return "", false
	}
	if !filepath.IsAbs(value) {
		value = filepath.Join(relativeTo, value)
	}
	return filepath.Clean(value), true
}

func readGitValue(root *os.Root, name, prefix string) (string, bool) {
	file, err := boundedio.OpenRegularNoFollow(root, name)
	if err != nil {
		return "", false
	}
	defer file.Close()
	data, err := boundedio.ReadAllContext(context.Background(), file, maxGitMetadataBytes)
	if err != nil || len(data) == 0 || bytes.IndexByte(data, 0) >= 0 {
		return "", false
	}
	value := strings.TrimSuffix(strings.TrimSuffix(string(data), "\n"), "\r")
	if strings.ContainsAny(value, "\r\n") || !strings.HasPrefix(value, prefix) {
		return "", false
	}
	value = strings.TrimPrefix(value, prefix)
	if value == "" {
		return "", false
	}
	return value, true
}

func samePath(a, b string) bool {
	relative, err := filepath.Rel(a, b)
	return err == nil && relative == "."
}

func bareRepositoryBoundary(dir string) bool {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return false
	}
	defer root.Close()
	for _, name := range []string{"HEAD", "config", "objects", "refs"} {
		if _, err := root.Lstat(name); err != nil {
			return !errors.Is(err, os.ErrNotExist)
		}
	}
	return true
}
