package query

import (
	"strings"

	"github.com/neur0map/prowl/internal/parse"
	"github.com/neur0map/prowl/internal/store"
)

// rustExternalReexportCalls follows root-level exports through Cargo path dependencies.
func (q *Querier) rustExternalReexportCalls(target rustModuleGraph, reachable map[string]bool, source func(string) (string, bool, error)) ([]rustReexportCandidate, bool, error) {
	indexed, err := q.s.AllFiles()
	if err != nil {
		return nil, false, err
	}
	var files []string
	for _, file := range indexed {
		if strings.HasSuffix(file.RelPath, ".rs") || strings.HasSuffix(file.RelPath, "Cargo.toml") {
			files = append(files, file.RelPath)
		}
	}
	graphs, err := rustBinaryModulesWithPackageFeatures(files, "", source, q.cargoFeatures, q.cargoFeaturesKnown, q.cargoPackageFeatures, q.rustCfg)
	if err != nil {
		return nil, false, err
	}
	_, limited := graphs[rustConditionalGraph]
	type exposure struct {
		graph rustModuleGraph
		name  string
	}
	// Traverse dependencies one edge at a time. The key includes the crate root
	// because different libraries may legitimately export the same name.
	var queue []exposure
	seen := map[string]bool{}
	for path := range reachable {
		parts := strings.Split(path, "::")
		public, err := rustPublicExportModule(target, parts[:len(parts)-1], source, q.rustCfg)
		if err != nil {
			return nil, limited, err
		}
		if !public {
			limited = true
			continue
		}
		queue = append(queue, exposure{target, path})
		seen[target.root+"\x00"+path] = true
	}
	var exposed []exposure
	for cursor := 0; cursor < len(queue); cursor++ {
		current := queue[cursor]
		visitedRoots := map[string]bool{}
		for _, list := range graphs {
			for _, dependent := range list {
				if !dependent.library || dependent.manifest == "" || dependent.manifest == current.graph.manifest || visitedRoots[dependent.root] {
					continue
				}
				visitedRoots[dependent.root] = true
				crates, uncertain, err := rustPathDependencyNames(dependent.manifest, current.graph.manifest, dependent.root, source, dependent.features, dependent.known, q.rustCfg)
				if err != nil {
					return nil, limited, err
				}
				limited = limited || uncertain
				if len(crates) == 0 {
					continue
				}
				text, complete, err := source(dependent.root)
				if err != nil {
					return nil, limited, err
				}
				if !complete {
					limited = true
					continue
				}
				manifest, complete, err := source(dependent.manifest)
				if err != nil {
					return nil, limited, err
				}
				if !complete {
					limited = true
					continue
				}
				edition, err := rustResolvedManifestEdition(dependent.manifest, manifest, source)
				if err != nil {
					return nil, limited, err
				}
				bindings, uncertain := rustReexportBindings(text, nil, dependent.features, dependent.known, q.rustCfg, edition)
				limited = limited || uncertain
				for _, crate := range crates {
					if rustExternalCrateShadowedForReexport(text, crate) {
						limited = true
						continue
					}
					for exported, imported := range bindings {
						parts := strings.Split(exported, "::")
						module, name := parts[:len(parts)-1], parts[len(parts)-1]
						raw := imported
						if len(module) > 0 && edition != "2015" {
							raw = strings.TrimPrefix(raw, strings.Join(module, "::")+"::")
						}
						if !rustExternalUseMatches(text, module, crate, name, raw) {
							continue
						}
						actual := exported
						if name == "*" {
							prefix := strings.TrimSuffix(raw, "::*")
							if !strings.HasPrefix(crate+"::"+current.name, prefix+"::") {
								continue
							}
							suffix := strings.TrimPrefix(crate+"::"+current.name, prefix+"::")
							first := strings.SplitN(suffix, "::", 2)[0]
							dest := strings.TrimSuffix(exported, "*")
							if _, exists := bindings[dest+first]; exists {
								continue
							}
							actual = dest + suffix
						} else if raw != crate+"::"+current.name {
							continue
						}
						actualParts := strings.Split(actual, "::")
						public, err := rustPublicExportModule(dependent, actualParts[:len(actualParts)-1], source, q.rustCfg)
						if err != nil {
							return nil, limited, err
						}
						if !public {
							limited = true
							continue
						}
						key := dependent.root + "\x00" + actual
						if seen[key] {
							continue
						}
						seen[key] = true
						next := exposure{dependent, actual}
						queue = append(queue, next)
						exposed = append(exposed, next)
					}
				}
			}
		}
	}
	var out []rustReexportCandidate
	for _, export := range exposed {
		parts := strings.Split(export.name, "::")
		exportModule, exportName := parts[:len(parts)-1], parts[len(parts)-1]
		candidateFiles := map[string]bool{}
		if err := q.s.WalkReferenceChunks(exportName, func(chunk store.ChunkBody) (bool, error) {
			if strings.HasSuffix(chunk.File, ".rs") {
				candidateFiles[chunk.File] = true
			}
			return true, nil
		}); err != nil {
			return nil, limited, err
		}
		for file := range candidateFiles {
			if len(graphs[file]) != 1 {
				limited = true
				continue
			}
			caller := graphs[file][0]
			text, complete, err := source(file)
			if err != nil {
				return nil, limited, err
			}
			if !complete {
				limited = true
				continue
			}
			if module, ok := export.graph.modules[file]; ok {
				calls := rustImportAliasCallPositionsForModulesWithFeatures(text, exportName, module, exportModule, caller.features, caller.known, q.rustCfg)
				for alias, positions := range calls {
					out = append(out, rustReexportCandidate{file: file, source: text, name: alias, positions: positions})
				}
				continue
			}
			var crates []string
			if caller.manifest == export.graph.manifest {
				crates = []string{caller.libraryName}
			} else {
				var uncertain bool
				crates, uncertain, err = rustPathDependencyNames(caller.manifest, export.graph.manifest, caller.root, source, caller.features, caller.known, q.rustCfg)
				if err != nil {
					return nil, limited, err
				}
				limited = limited || uncertain
			}
			for _, crate := range crates {
				if crate == "" || !rustExternalImportMentions(text, crate, exportName) {
					continue
				}
				if rustExternalCrateShadowed(text, crate) {
					limited = true
					continue
				}
				calls := rustImportAliasCallsFromCrate(text, exportName, caller.modules[file], exportModule, caller.features, caller.known, crate, q.rustCfg)
				for alias, positions := range calls {
					out = append(out, rustReexportCandidate{file: file, source: text, name: alias, positions: positions})
				}
			}
		}
	}
	return out, limited, nil
}

func rustBareExternalReexport(source, crate, name string) bool {
	src := []byte(source)
	tree, err := parse.Parse("rust", src)
	if err != nil {
		return false
	}
	defer tree.Close()
	root := tree.RootNode()
	if root.HasError() {
		return false
	}
	for i := uint32(0); i < root.NamedChildCount(); i++ {
		item := root.NamedChild(i)
		if item.Type() != "use_declaration" {
			continue
		}
		arg := item.ChildByFieldName("argument")
		if arg.IsNull() {
			continue
		}
		if arg.Type() == "use_as_clause" {
			path, alias := arg.ChildByFieldName("path"), arg.ChildByFieldName("alias")
			if !path.IsNull() && !alias.IsNull() && alias.Content(src) == name && strings.HasPrefix(path.Content(src), crate+"::") {
				return true
			}
		} else if arg.Type() == "scoped_identifier" {
			path := arg.Content(src)
			if strings.HasPrefix(path, crate+"::") && strings.HasSuffix(path, "::"+name) {
				return true
			}
		}
	}
	return false
}
