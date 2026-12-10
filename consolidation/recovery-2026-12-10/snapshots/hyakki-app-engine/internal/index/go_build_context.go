package index

import (
	"bufio"
	"bytes"
	"context"
	"debug/buildinfo"
	"errors"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"

	"github.com/neur0map/prowl/internal/boundedio"
	"github.com/neur0map/prowl/internal/gomod"
)

func indexedGoBuildContext(ctx context.Context, root string, rels []string) (map[string]gomod.BuildFile, error) {
	dir, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	return indexedGoBuildContextRoot(ctx, root, dir, rels)
}

func indexedGoBuildContextRoot(ctx context.Context, root string, dir *os.Root, rels []string) (map[string]gomod.BuildFile, error) {
	files := make(map[string]gomod.BuildFile)
	var flags string
	var flagsKnown, flagsLoaded bool
	for _, rel := range rels {
		base := path.Base(rel)
		if base != "go.mod" && base != "go.work" {
			continue
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !flagsLoaded {
			flags, flagsKnown = effectiveGoFlagsRoot(ctx, root, dir)
			flagsLoaded = true
		}
		entry := gomod.BuildFile{VendorPresent: goVendorPresent(dir, path.Dir(rel), flags, flagsKnown), FlagsUnknown: goFlagsUnknown(flags, flagsKnown)}
		file, err := boundedio.OpenRegular(dir, rel)
		if err == nil {
			data, readErr := boundedio.ReadAllContext(ctx, file, 1<<20)
			file.Close()
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if readErr == nil {
				entry.Readable = true
				entry.Replacements, entry.ReplacementsValid = gomod.ParseReplacements(data)
				if base == "go.mod" {
					entry.Requires, entry.RequiresValid = gomod.ParseRequires(data)
				}
				if base == "go.work" {
					entry.Uses, entry.UsesValid = gomod.ParseWorkspaceUses(data)
				}
			}
		}
		files[rel] = entry
	}
	return files, nil
}

// effectiveGoFlags follows Go's process, user GOENV, then GOROOT go.env
// precedence without running a Go executable. Only the relevant keys are kept.
func effectiveGoFlags(ctx context.Context, root string) (string, bool) {
	dir, err := os.OpenRoot(root)
	if err != nil {
		return "", false
	}
	defer dir.Close()
	return effectiveGoFlagsRoot(ctx, root, dir)
}

func effectiveGoFlagsRoot(ctx context.Context, root string, dir *os.Root) (string, bool) {
	if flags := os.Getenv("GOFLAGS"); flags != "" {
		return strings.TrimSpace(flags), true
	}
	userFile := os.Getenv("GOENV")
	if userFile == "" {
		dir, err := os.UserConfigDir()
		if err != nil || dir == "" {
			return "", false
		}
		userFile = filepath.Join(dir, "go", "env")
	}
	var flags, configRoot string
	var hasFlags, hasRoot bool
	if userFile != "off" {
		var ok bool
		if !filepath.IsAbs(userFile) {
			flags, hasFlags, configRoot, hasRoot, ok = readGoEnvRoot(ctx, dir, userFile)
		} else {
			flags, hasFlags, configRoot, hasRoot, ok = readGoEnv(ctx, userFile)
		}
		if !ok {
			return "", false
		}
		if hasFlags {
			return strings.TrimSpace(flags), true
		}
	}
	goRoot := ""
	if hasRoot {
		goRoot = configRoot
	}
	if goRoot == "" {
		goRoot = os.Getenv("GOROOT")
	}
	if goRoot == "" {
		binary, err := exec.LookPath("go")
		if err != nil {
			return "", errors.Is(err, exec.ErrNotFound)
		}
		binary, err = filepath.EvalSymlinks(binary)
		if err != nil {
			return "", false
		}
		info, err := buildinfo.ReadFile(binary)
		if err != nil || info.Path != "cmd/go" {
			return "", false
		}
		for _, candidate := range []string{filepath.Dir(filepath.Dir(binary)), filepath.Dir(filepath.Dir(filepath.Dir(binary)))} {
			toolDir, err := os.Stat(filepath.Join(candidate, "pkg", "tool"))
			if err == nil && toolDir.IsDir() {
				goRoot = candidate
				break
			}
		}
		if goRoot == "" {
			return "", false
		}
	}
	if !filepath.IsAbs(goRoot) {
		goRoot = filepath.Join(root, goRoot)
	}
	flags, hasFlags, _, _, ok := readGoEnv(ctx, filepath.Join(goRoot, "go.env"))
	if !ok {
		return "", false
	}
	if hasFlags {
		return strings.TrimSpace(flags), true
	}
	return "", true
}

func readGoEnvRoot(ctx context.Context, root *os.Root, name string) (flags string, hasFlags bool, goRoot string, hasRoot bool, ok bool) {
	f, err := boundedio.OpenRegular(root, name)
	if errors.Is(err, os.ErrNotExist) {
		return "", false, "", false, true
	}
	if err != nil {
		return "", false, "", false, false
	}
	defer f.Close()
	return readGoEnvFile(ctx, f)
}

func readGoEnv(ctx context.Context, file string) (flags string, hasFlags bool, goRoot string, hasRoot bool, ok bool) {
	info, err := os.Stat(file)
	if errors.Is(err, os.ErrNotExist) {
		return "", false, "", false, true
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > 1024*1024 {
		return "", false, "", false, false
	}
	f, err := os.Open(file)
	if err != nil {
		return "", false, "", false, false
	}
	defer f.Close()
	return readGoEnvFile(ctx, f)
}

func readGoEnvFile(ctx context.Context, f *os.File) (flags string, hasFlags bool, goRoot string, hasRoot bool, ok bool) {
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > 1024*1024 {
		return "", false, "", false, false
	}
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 4096), 1024*1024)
	for scanner.Scan() {
		if ctx.Err() != nil {
			return "", false, "", false, false
		}
		line := scanner.Bytes()
		if value, found := bytes.CutPrefix(line, []byte("GOFLAGS=")); found {
			flags, hasFlags = string(value), true
		}
		if value, found := bytes.CutPrefix(line, []byte("GOROOT=")); found {
			goRoot, hasRoot = string(value), true
		}
	}
	if scanner.Err() != nil {
		return "", false, "", false, false
	}
	return flags, hasFlags, goRoot, hasRoot, true
}

// A vendor directory can replace module-cache and local-replacement sources.
// Unknown settings and unreadable paths remain conservative.
func goVendorPresent(root *os.Root, dir, flags string, known bool) bool {
	if !known {
		return true
	}
	switch flags {
	case "-mod=mod", "-mod=readonly":
		return false
	case "":
		if root == nil {
			return true
		}
		_, err := root.Stat(filepath.Join(filepath.FromSlash(dir), "vendor"))
		return err == nil || !errors.Is(err, os.ErrNotExist)
	default:
		return true
	}
}

func goFlagsUnknown(flags string, known bool) bool {
	if !known {
		return true
	}
	switch flags {
	case "", "-mod=mod", "-mod=readonly", "-mod=vendor":
		return false
	default:
		return true
	}
}
