package graph

import (
	"github.com/neur0map/prowl/internal/cppcommands"
	"github.com/neur0map/prowl/internal/cppcontext"
	"github.com/neur0map/prowl/internal/store"
	"os"
)

// cppHeaderContexts carries each translation unit's search paths through all
// indexed include targets, including targets that disagree between commands.
func cppHeaderContexts(root string, pinned *os.Root, db cppcommands.Database, edges []store.EdgeRow, files map[string]int64, byID map[int64]store.File, sources map[string][]byte, conditionCache *cppcommands.ConditionCache) (cppcommands.Database, map[string]bool) {
	inherited := make(map[string]bool)
	for {
		contexts, changed := cppHeaderContextsPass(root, pinned, db, edges, files, byID, inherited, sources, conditionCache)
		if !changed {
			return contexts, inherited
		}
	}
}

func cppHeaderContextsPass(root string, pinned *os.Root, db cppcommands.Database, edges []store.EdgeRow, files map[string]int64, byID map[int64]store.File, inherited map[string]bool, sources map[string][]byte, conditionCache *cppcommands.ConditionCache) (cppcommands.Database, bool) {
	changed := false
	type state struct {
		file    string
		command int
	}
	var commands []cppcommands.Search
	var queue []state
	seen := make(map[state]bool)
	enqueue := func(s state) {
		if !seen[s] {
			seen[s] = true
			queue = append(queue, s)
		}
	}
	interned := make(map[string]int)
	contexts := make(cppcommands.Database)
	byFile := make(map[string][]store.EdgeRow)
	for _, e := range edges {
		if byID[e.FileID].Lang == "cpp" && (e.Kind == "includes" || e.Kind == "includes_system" || e.Kind == "includes_compiler_macro" || e.Kind == "includes_compiler_macro_direct") {
			byFile[e.File] = append(byFile[e.File], e)
		}
	}
	for file, searches := range db {
		for _, search := range searches {
			key := cppcontext.Key(search)
			id, ok := interned[key]
			if !ok {
				id = len(commands)
				interned[key] = id
				commands = append(commands, search)
			}
			enqueue(state{file, id})
			for _, forced := range search.Forced {
				target := cppForcedTarget(root, pinned, forced, search, files)
				if target != 0 && byID[target].Lang == "cpp" {
					targetFile := byID[target].RelPath
					if targetFile != file {
						if _, direct := db[targetFile]; direct && !inherited[targetFile] {
							inherited[targetFile] = true
							changed = true
						}
					}
					enqueue(state{targetFile, id})
				}
			}
		}
	}
	for len(queue) > 0 {
		current := queue[0]
		queue = queue[1:]
		command := commands[current.command]
		contexts[current.file] = append(contexts[current.file], command)
		for _, e := range byFile[current.file] {
			if e.Kind == "includes_compiler_macro" || e.Kind == "includes_compiler_macro_direct" {
				if inherited[current.file] {
					continue
				}
				direct := false
				for _, candidate := range db[current.file] {
					if cppcontext.Key(candidate) == cppcontext.Key(command) {
						direct = true
						break
					}
				}
				if !direct {
					continue
				}
			}
			id, ok := resolveCppInclude(root, pinned, e, []cppcommands.Search{command}, files, sources[e.File], conditionCache)
			if ok && id != e.FileID && byID[id].Lang == "cpp" {
				target := byID[id].RelPath
				if _, direct := db[target]; direct && !inherited[target] {
					inherited[target] = true
					changed = true
				}
				enqueue(state{target, current.command})
			}
		}
	}
	return contexts, changed
}
