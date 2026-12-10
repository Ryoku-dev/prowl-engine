package graph

import (
	"github.com/neur0map/prowl/internal/cppcommands"
	"github.com/neur0map/prowl/internal/store"
	"os"
	"path/filepath"
)

func cppForcedTarget(root string, pinned *os.Root, forced cppcommands.ForcedInclude, search cppcommands.Search, files map[string]int64) int64 {
	var err error
	root, err = filepath.Abs(root)
	if err != nil {
		return 0
	}
	for _, candidate := range cppcommands.ForcedPaths(forced, search) {
		info, err := cppcommands.StatCandidate(root, pinned, candidate)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil || !info.Mode().IsRegular() {
			return 0
		}
		rel, err := filepath.Rel(root, candidate)
		if err != nil {
			return 0
		}
		return files[filepath.ToSlash(rel)]
	}
	return 0
}

func cppForcedEdges(root string, pinned *os.Root, db cppcommands.Database, files map[string]int64) []store.PkgEdge {
	var result []store.PkgEdge
	for file, commands := range db {
		src := files[file]
		if src == 0 || len(commands) == 0 {
			continue
		}
		var common map[int64]bool
		for _, command := range commands {
			targets := make(map[int64]bool)
			for _, forced := range command.Forced {
				if id := cppForcedTarget(root, pinned, forced, command, files); id != 0 && id != src {
					targets[id] = true
				}
			}
			if common == nil {
				common = targets
			} else {
				for id := range common {
					if !targets[id] {
						delete(common, id)
					}
				}
			}
		}
		for id := range common {
			result = append(result, store.PkgEdge{FileID: src, DstFileID: id, Raw: "compiler forced include"})
		}
	}
	return result
}
