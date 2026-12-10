package index

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/neur0map/prowl/internal/cppcommands"
	"github.com/neur0map/prowl/internal/cppcontext"
)

// Follow each compilation separately so shadow files in header search paths
// invalidate the same inherited resolutions that graph construction uses.
func cppContextProbes(ctx context.Context, root string, db cppcommands.Database, includes map[string][]cppInclude) ([]string, error) {
	pinned, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	defer pinned.Close()
	return cppContextProbesRoot(ctx, root, pinned, db, includes)
}

func cppContextProbesRoot(ctx context.Context, root string, pinned *os.Root, db cppcommands.Database, includes map[string][]cppInclude) ([]string, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	type state struct {
		file    string
		command int
	}
	var searches []cppcommands.Search
	var queue []state
	seen := make(map[state]bool)
	enqueue := func(s state) {
		if !seen[s] {
			seen[s] = true
			queue = append(queue, s)
		}
	}
	interned := make(map[string]int)
	for file, commands := range db {
		for _, command := range commands {
			key := cppcontext.Key(command)
			id, ok := interned[key]
			if !ok {
				id = len(searches)
				interned[key] = id
				searches = append(searches, command)
			}
			enqueue(state{file, id})
		}
	}
	var probes []string
	conditionCache := cppcommands.NewConditionCache(4 << 20)
	for len(queue) > 0 {
		current := queue[0]
		queue = queue[1:]
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		direct := false
		for _, command := range db[current.file] {
			if cppcontext.Key(command) == cppcontext.Key(searches[current.command]) {
				direct = true
				break
			}
		}
		if direct {
			for _, forced := range searches[current.command].Forced {
				for _, candidate := range cppcommands.ForcedPaths(forced, searches[current.command]) {
					if err := ctx.Err(); err != nil {
						return nil, err
					}
					info, statErr := cppcommands.StatCandidate(root, pinned, candidate)
					if statErr != nil {
						probes = append(probes, fmt.Sprintf("%s\x00error\x00%v", candidate, statErr))
						if os.IsNotExist(statErr) {
							continue
						}
						break
					}
					probes = append(probes, fmt.Sprintf("%s\x00mode\x00%d", candidate, info.Mode()))
					if info.Mode().IsRegular() {
						rel, err := filepath.Rel(root, candidate)
						if err == nil {
							rel = filepath.ToSlash(rel)
							if _, ok := includes[rel]; ok {
								enqueue(state{rel, current.command})
							}
						}
					}
					break
				}
			}
		}
		for _, include := range includes[current.file] {
			if include.line > 0 {
				condition, err := conditionCache.At(ctx, current.file, include.conditionSource, include.line, searches[current.command])
				if err != nil {
					return nil, err
				}
				if condition != 1 {
					continue
				}
			}
			includePath, system := include.path, include.system
			if include.compilerMacro {
				// Command-line macros are reliable only at a translation unit's start.
				direct := false
				for _, command := range db[current.file] {
					if cppcontext.Key(command) == cppcontext.Key(searches[current.command]) {
						direct = true
						break
					}
				}
				if !direct {
					continue
				}
				cmd := cppcommands.WithNeutralForcedMacrosRoot(root, pinned, searches[current.command], func(rel string) bool { _, exists := includes[rel]; return exists })
				var ok bool
				if include.compilerMacroDirect {
					includePath, system, ok = cmd.DirectHeaderMacro(include.path)
					if ok {
						ok = cppcommands.PriorIncludesSafeRoot(root, pinned, current.file, include.path, searches[current.command], func(rel string) bool { _, exists := includes[rel]; return exists })
					}
				} else {
					includePath, system, ok = cmd.HeaderMacro(include.path)
				}
				if !ok {
					continue
				}
			}
			for _, candidate := range cppcommands.CandidatePaths(root, current.file, includePath, system, searches[current.command]) {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				info, statErr := cppcommands.StatCandidate(root, pinned, candidate)
				if statErr != nil {
					probes = append(probes, fmt.Sprintf("%s\x00error\x00%v", candidate, statErr))
					if os.IsNotExist(statErr) {
						continue
					}
					break
				}
				probes = append(probes, fmt.Sprintf("%s\x00mode\x00%d", candidate, info.Mode()))
				if info.Mode().IsRegular() {
					rel, err := filepath.Rel(root, candidate)
					if err == nil {
						rel = filepath.ToSlash(rel)
						if _, ok := includes[rel]; ok {
							enqueue(state{rel, current.command})
						}
					}
				}
				break
			}
		}
	}
	return probes, nil
}
