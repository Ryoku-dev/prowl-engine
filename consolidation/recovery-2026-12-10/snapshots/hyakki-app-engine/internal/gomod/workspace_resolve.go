package gomod

import (
	"path"
	"strings"
)

// IndexedImportDir resolves only the unambiguous local module and workspace
// cases represented by the indexed build files. Replacements need the selected
// build list and are left unresolved when they could affect the import.
func (modules Modules) IndexedImportDir(caller, importPath string, files map[string]BuildFile, mode string) (string, bool) {
	callerDir, ok := modules.moduleDir(caller)
	if !ok || mode == "other" {
		return "", false
	}
	var work BuildFile
	hasWork := false
	workDir := ""
	if strings.HasPrefix(mode, "work:") {
		name := strings.TrimPrefix(mode, "work:")
		if name == "" || path.Clean(name) != name || strings.HasPrefix(name, "/") || name == ".." || strings.HasPrefix(name, "../") {
			return "", false
		}
		var found bool
		work, found = files[name]
		if !found {
			return "", false
		}
		hasWork, workDir = true, path.Dir(name)
	} else if mode != "off" {
		for dir := path.Dir(caller); ; dir = path.Dir(dir) {
			if entry, found := files[path.Join(dir, "go.work")]; found {
				work, hasWork, workDir = entry, true, dir
				break
			}
			if dir == "." {
				break
			}
		}
	}
	if !hasWork {
		if mode == "auto-parent" {
			return "", false
		}
		entry, exists := files[path.Join(callerDir, "go.mod")]
		if !exists || !entry.Readable || entry.FlagsUnknown || !entry.RequiresValid || !entry.ReplacementsValid {
			return "", false
		}
		var matching []Replacement
		for _, replacement := range entry.Replacements {
			if importPath == replacement.OldPath || strings.HasPrefix(importPath, replacement.OldPath+"/") {
				matching = append(matching, replacement)
			}
		}
		if len(matching) > 0 {
			if entry.VendorPresent {
				return "", false
			}
			if len(matching) != 1 || matching[0].OldVersion != "" || matching[0].NewVersion != "" {
				return "", false
			}
			required := false
			for _, requirement := range entry.Requires {
				if requirement.Path == matching[0].OldPath {
					required = true
				} else if importPath == requirement.Path || strings.HasPrefix(importPath, requirement.Path+"/") {
					return "", false
				}
			}
			if !required {
				return "", false
			}
			matching[0].Active = true
			matching[0].BaseDir = callerDir
			matching[0].BaseKnown = true
			return modules.ImportDirForCaller(caller, importPath, ImportContext{Replacements: matching, Complete: true})
		}
	}
	var activeDirs []string
	if hasWork {
		if !work.Readable || work.FlagsUnknown || !work.UsesValid || !work.ReplacementsValid {
			return "", false
		}
		seen := make(map[string]bool)
		seenModules := make(map[string]bool)
		for _, use := range work.Uses {
			if strings.HasPrefix(use, "/") {
				return "", false
			}
			dir := path.Clean(path.Join(workDir, use))
			if dir == ".." || strings.HasPrefix(dir, "../") || seen[dir] {
				return "", false
			}
			if !validModulePath(modules[dir]) || seenModules[modules[dir]] {
				return "", false
			}
			seenModules[modules[dir]] = true
			seen[dir] = true
			activeDirs = append(activeDirs, dir)
		}
		if !seen[callerDir] || !workspaceReplacementsConsistent(work, activeDirs, files) {
			return "", false
		}

		var matching []Replacement
		for _, replacement := range work.Replacements {
			if importPath == replacement.OldPath || strings.HasPrefix(importPath, replacement.OldPath+"/") {
				matching = append(matching, replacement)
			}
		}
		if len(matching) > 0 {
			if work.VendorPresent {
				return "", false
			}
			if len(matching) != 1 || matching[0].OldVersion != "" || matching[0].NewVersion != "" {
				return "", false
			}
			required := false
			for _, dir := range activeDirs {
				entry, exists := files[path.Join(dir, "go.mod")]
				if !exists || !entry.Readable || !entry.RequiresValid || !entry.ReplacementsValid {
					return "", false
				}
				// A workspace main module can provide the same import independently.
				module := modules[dir]
				if importPath == module || strings.HasPrefix(importPath, module+"/") {
					return "", false
				}
				for _, requirement := range entry.Requires {
					if requirement.Path == matching[0].OldPath {
						required = true
					} else if importPath == requirement.Path || strings.HasPrefix(importPath, requirement.Path+"/") {
						return "", false
					}
				}
			}
			if !required {
				return "", false
			}
			if seen[path.Clean(path.Join(workDir, matching[0].NewPath))] {
				return "", false
			}
			matching[0].Active = true
			matching[0].BaseDir = workDir
			matching[0].BaseKnown = true
			return modules.ImportDirForCaller(caller, importPath, ImportContext{Replacements: matching, Complete: true})
		}
	} else {
		activeDirs = []string{callerDir}
	}
	target, ok := modules.ImportDir(importPath)
	if !ok {
		return "", false
	}
	targetDir, ok := modules.moduleDir(path.Join(target, "__package__.go"))
	if !ok {
		return "", false
	}
	if hasWork {
		found := false
		for _, dir := range activeDirs {
			found = found || dir == targetDir
		}
		if !found {
			return "", false
		}
	} else if callerDir != targetDir {
		return "", false
	}
	for _, dir := range activeDirs {
		entry, exists := files[path.Join(dir, "go.mod")]
		if !exists || !entry.Readable || !entry.RequiresValid || !entry.ReplacementsValid || replacementsAffect(entry.Replacements, importPath) {
			return "", false
		}
		for _, requirement := range entry.Requires {
			if requirement.Path != modules[targetDir] && (importPath == requirement.Path || strings.HasPrefix(importPath, requirement.Path+"/")) {
				return "", false
			}
		}
	}
	return target, true
}

func replacementsAffect(replacements []Replacement, importPath string) bool {
	for _, replacement := range replacements {
		if importPath == replacement.OldPath || strings.HasPrefix(importPath, replacement.OldPath+"/") {
			return true
		}
	}
	return false
}

// Conflicting main-module replacements make the entire workspace invalid,
// including imports unrelated to the conflict. A workspace directive for the
// same module and version (or its wildcard) overrides those replacements.
func workspaceReplacementsConsistent(work BuildFile, activeDirs []string, files map[string]BuildFile) bool {
	type key struct{ module, version string }
	overrides := make(map[key]bool)
	for _, replacement := range work.Replacements {
		k := key{replacement.OldPath, replacement.OldVersion}
		if overrides[k] {
			return false
		}
		overrides[k] = true
	}
	targets := make(map[key]string)
	for _, dir := range activeDirs {
		entry, exists := files[path.Join(dir, "go.mod")]
		if !exists || !entry.Readable || !entry.ReplacementsValid {
			return false
		}
		for _, replacement := range entry.Replacements {
			k := key{replacement.OldPath, replacement.OldVersion}
			if overrides[key{replacement.OldPath, ""}] || overrides[k] {
				continue
			}
			target := replacement.NewPath + "@" + replacement.NewVersion
			if replacement.NewVersion == "" && (replacement.NewPath == "." || replacement.NewPath == ".." || strings.HasPrefix(replacement.NewPath, "./") || strings.HasPrefix(replacement.NewPath, "../")) {
				target = path.Clean(path.Join(dir, replacement.NewPath)) + "@"
			}
			if previous, exists := targets[k]; exists && previous != target {
				return false
			}
			targets[k] = target
		}
	}
	return true
}
