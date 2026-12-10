package query

import (
	sitter "github.com/alexaandru/go-tree-sitter-bare"
	"github.com/neur0map/prowl/internal/parse"
	"github.com/neur0map/prowl/internal/store"
	"sort"
	"strings"
)

// rustReexportBindings returns explicit public use edges relative to the crate.
// A true limited result means an export could not be resolved from this source.
func rustReexportBindings(source string, module []string, features []string, known bool, cfg map[string]bool, editions ...string) (map[string]string, bool) {
	src := []byte(source)
	tree, err := parse.Parse("rust", src)
	if err != nil {
		return nil, true
	}
	defer tree.Close()
	root := tree.RootNode()
	if root.HasError() {
		return nil, true
	}
	enabled := map[string]bool{}
	for _, f := range features {
		enabled[f] = true
	}
	result := map[string]string{}
	ambiguous := map[string]bool{}
	limited := false
	edition := ""
	if len(editions) != 0 {
		edition = editions[0]
	}
	normalize := func(p string) string {
		parts := strings.Split(p, "::")
		if len(parts) == 0 {
			return ""
		}
		var out []string
		switch parts[0] {
		case "crate":
			parts = parts[1:]
		case "self":
			out = append(out, module...)
			parts = parts[1:]
		case "super":
			out = append(out, module...)
		default:
			// At the crate root a bare path may refer to either a local item or
			// an external crate. The graph can prove a local edge later, but it
			// cannot rule out unresolved external edges here.
			if len(module) != 0 && edition == "" {
				return ""
			}
			if edition != "2015" {
				out = append(out, module...)
			}
			limited = true
		}
		for _, part := range parts {
			switch part {
			case "super":
				if len(out) == 0 {
					return ""
				}
				out = out[:len(out)-1]
			case "", "self", "crate":
				return ""
			default:
				out = append(out, part)
			}
		}
		return strings.Join(out, "::")
	}
	add := func(p, name string) {
		resolved := normalize(p)
		if resolved == "" || name == "" || name == "_" {
			limited = true
			return
		}
		exported := strings.Join(append(append([]string{}, module...), name), "::")
		if _, ok := result[exported]; ok {
			ambiguous[exported] = true
			limited = true
			return
		}
		result[exported] = resolved
	}
	var visit func(sitter.Node, string)
	visit = func(n sitter.Node, prefix string) {
		switch n.Type() {
		case "scoped_use_list":
			p, l := n.ChildByFieldName("path"), n.ChildByFieldName("list")
			if p.IsNull() || l.IsNull() {
				limited = true
				return
			}
			visit(l, prefix+p.Content(src)+"::")
		case "use_list":
			for i := uint32(0); i < n.NamedChildCount(); i++ {
				visit(n.NamedChild(i), prefix)
			}
		case "use_as_clause":
			p, a := n.ChildByFieldName("path"), n.ChildByFieldName("alias")
			if p.IsNull() || a.IsNull() || a.Type() != "identifier" {
				limited = true
				return
			}
			add(prefix+p.Content(src), a.Content(src))
		case "use_wildcard":
			p := prefix + n.Content(src)
			if !strings.HasSuffix(p, "::*") {
				limited = true
				return
			}
			add(p, "*")
		case "scoped_identifier", "identifier":
			p := prefix + n.Content(src)
			parts := strings.Split(p, "::")
			add(p, parts[len(parts)-1])
		default:
			limited = true
		}
	}
	active, uncertain := true, false
	for i := uint32(0); i < root.NamedChildCount(); i++ {
		item := root.NamedChild(i)
		if item.Type() == "attribute_item" {
			attr := item.Content(src)
			if expanded, is, determined := rustExpandCfgAttr(attr, enabled, known, cfg); is {
				if !determined {
					uncertain = true
					continue
				}
				attr = expanded
			}
			if is, value, determined := rustCfgFeatureValue(attr, enabled, known, cfg); is {
				if !determined {
					uncertain = true
				} else if !value {
					active = false
				}
			} else if rustConditionalAttribute.MatchString(attr) {
				uncertain = true
			}
			continue
		}
		if item.Type() == "line_comment" || item.Type() == "block_comment" {
			continue
		}
		on, unknown := active, uncertain
		active, uncertain = true, false
		if item.Type() == "mod_item" {
			body, name := item.ChildByFieldName("body"), item.ChildByFieldName("name")
			if !body.IsNull() && !name.IsNull() && on {
				if unknown {
					limited = true
					continue
				}
				bodyText := body.Content(src)
				if len(bodyText) < 2 {
					limited = true
					continue
				}
				nested, uncertain := rustReexportBindings(bodyText[1:len(bodyText)-1], append(append([]string{}, module...), name.Content(src)), features, known, cfg, edition)
				limited = limited || uncertain
				for key, value := range nested {
					if _, exists := result[key]; exists {
						ambiguous[key] = true
						limited = true
					} else {
						result[key] = value
					}
				}
			}
			continue
		}
		if item.Type() != "use_declaration" {
			continue
		}
		public := false
		for j := uint32(0); j < item.NamedChildCount(); j++ {
			c := item.NamedChild(j)
			if c.Type() == "visibility_modifier" && strings.TrimSpace(c.Content(src)) == "pub" {
				public = true
			}
		}
		if !public || !on {
			continue
		}
		if unknown {
			limited = true
			continue
		}
		visit(item.ChildByFieldName("argument"), "")
	}
	for name := range ambiguous {
		delete(result, name)
	}
	return result, limited
}

type rustReexportCandidate struct {
	file, source, name string
	positions          map[int]map[int]bool
}

// rustReexportCalls follows explicit public re-export edges inside each target
// crate and searches the index for the exposed names, which need not contain
// the original function name.
func (q *Querier) rustReexportCalls(graphs map[string][]rustModuleGraph, targetFile, targetName string, inline []string, targetLine, targetColumn int, source func(string) (string, bool, error)) ([]rustReexportCandidate, bool, error) {
	var out []rustReexportCandidate
	limited := false
	seenRoots := map[string]bool{}
	var allGraphs map[string][]rustModuleGraph
	for _, graph := range graphs[targetFile] {
		if seenRoots[graph.root] {
			continue
		}
		seenRoots[graph.root] = true
		module, ok := graph.modules[targetFile]
		text, complete, err := source(targetFile)
		if err != nil {
			return nil, limited, err
		}
		if !complete {
			limited = true
			continue
		}
		active, uncertain, parsed := rustFilterConditionalCalls(text, map[int][]int{targetLine - 1: {targetColumn}}, graph.features, graph.known, q.rustCfg)
		limited = limited || uncertain
		if !parsed || len(active[targetLine-1]) == 0 {
			continue
		}
		if !ok {
			continue
		}
		target := strings.Join(append(append(append([]string{}, module...), inline...), targetName), "::")
		edition := ""
		if graph.manifest != "" {
			manifest, complete, err := source(graph.manifest)
			if err != nil {
				return nil, limited, err
			}
			if complete {
				edition, err = rustResolvedManifestEdition(graph.manifest, manifest, source)
				if err != nil {
					return nil, limited, err
				}
			}
		}
		edges := map[string]string{}
		ambiguous := map[string]bool{}
		for file, mod := range graph.modules {
			text, complete, err := source(file)
			if err != nil {
				return nil, limited, err
			}
			if !complete {
				limited = true
				continue
			}
			bindings, uncertain := rustReexportBindings(text, mod, graph.features, graph.known, q.rustCfg, edition)
			limited = limited || uncertain
			for exported, imported := range bindings {
				if _, exists := edges[exported]; exists || ambiguous[exported] {
					delete(edges, exported)
					ambiguous[exported] = true
					limited = true
				} else {
					edges[exported] = imported
				}
			}
		}
		reachable, traversalLimited, err := rustReachableReexports(target, edges, ambiguous, graph, source, q.rustCfg)
		if err != nil {
			return nil, limited, err
		}
		limited = limited || traversalLimited
		if graph.library && rustPublicRootFunction(text, targetName, targetLine) {
			extra, uncertain, err := q.rustExternalReexportCalls(graph, reachable, source)
			if err != nil {
				return nil, limited, err
			}
			limited = limited || uncertain
			out = append(out, extra...)
		}
		for exported := range reachable {
			if exported == target {
				continue
			}
			if !rustPublicRootFunction(text, targetName, targetLine) {
				limited = true
				continue
			}
			parts := strings.Split(exported, "::")
			externalPublic := false
			if graph.library {
				var err error
				externalPublic, err = rustPublicExportModule(graph, parts[:len(parts)-1], source, q.rustCfg)
				if err != nil {
					return nil, limited, err
				}
				if !externalPublic {
					limited = true
				}
			}
			name := parts[len(parts)-1]
			exportModule := parts[:len(parts)-1]
			files := map[string]bool{}
			err := q.s.WalkReferenceChunks(name, func(chunk store.ChunkBody) (bool, error) {
				if strings.HasSuffix(chunk.File, ".rs") {
					files[chunk.File] = true
				}
				return true, nil
			})
			if err != nil {
				return nil, limited, err
			}
			for file := range files {
				callerModule, ok := graph.modules[file]
				if !ok && graph.library && externalPublic {
					if allGraphs == nil {
						indexed, err := q.s.AllFiles()
						if err != nil {
							return nil, limited, err
						}
						var files []string
						for _, f := range indexed {
							if strings.HasSuffix(f.RelPath, ".rs") || strings.HasSuffix(f.RelPath, "Cargo.toml") {
								files = append(files, f.RelPath)
							}
						}
						allGraphs, err = rustBinaryModulesWithPackageFeatures(files, "", source, q.cargoFeatures, q.cargoFeaturesKnown, q.cargoPackageFeatures, q.rustCfg)
						if err != nil {
							return nil, limited, err
						}
						if _, uncertain := allGraphs[rustConditionalGraph]; uncertain {
							limited = true
						}
					}
					if len(allGraphs[file]) > 1 {
						limited = true
						continue
					}
					callerText, complete, err := source(file)
					if err != nil {
						return nil, limited, err
					}
					if !complete {
						limited = true
						continue
					}
					for _, callerGraph := range allGraphs[file] {
						if callerGraph.manifest == "" {
							limited = true
							continue
						}
						var crates []string
						if callerGraph.manifest == graph.manifest {
							crates = []string{callerGraph.libraryName}
						} else {
							var uncertain bool
							crates, uncertain, err = rustPathDependencyNames(callerGraph.manifest, graph.manifest, callerGraph.root, source, callerGraph.features, callerGraph.known, q.rustCfg)
							if err != nil {
								return nil, limited, err
							}
							limited = limited || uncertain
						}
						for _, crate := range crates {
							if crate == "" || !rustExternalImportMentions(callerText, crate, name) {
								continue
							}
							if rustExternalCrateShadowed(callerText, crate) {
								limited = true
								continue
							}
							calls := rustImportAliasCallsFromCrate(callerText, name, callerGraph.modules[file], exportModule, callerGraph.features, callerGraph.known, crate, q.rustCfg)
							if len(calls) == 0 {
								limited = true
							}
							for alias, positions := range calls {
								out = append(out, rustReexportCandidate{file: file, source: callerText, name: alias, positions: positions})
							}
						}
					}
					continue
				}
				if len(graphs[file]) > 1 {
					limited = true
					continue
				}
				if !ok {
					continue
				}
				text, complete, err := source(file)
				if err != nil {
					return nil, limited, err
				}
				if !complete {
					limited = true
					continue
				}
				calls := rustImportAliasCallPositionsForModulesWithFeatures(text, name, callerModule, exportModule, graph.features, graph.known, q.rustCfg)
				for alias, positions := range calls {
					out = append(out, rustReexportCandidate{file: file, source: text, name: alias, positions: positions})
				}
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].file != out[j].file {
			return out[i].file < out[j].file
		}
		return out[i].name < out[j].name
	})
	merged := out[:0]
	for _, candidate := range out {
		if len(merged) == 0 || merged[len(merged)-1].file != candidate.file || merged[len(merged)-1].name != candidate.name {
			merged = append(merged, candidate)
			continue
		}
		previous := &merged[len(merged)-1]
		for row, cols := range candidate.positions {
			if previous.positions[row] == nil {
				previous.positions[row] = map[int]bool{}
			}
			for col := range cols {
				previous.positions[row][col] = true
			}
		}
	}
	return merged, limited, nil
}

func rustPublicRootFunction(source, name string, line int) bool {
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
	var find func(sitter.Node) bool
	find = func(scope sitter.Node) bool {
		for i := uint32(0); i < scope.NamedChildCount(); i++ {
			n := scope.NamedChild(i)
			if n.Type() == "mod_item" {
				body := n.ChildByFieldName("body")
				if !body.IsNull() && find(body) {
					return true
				}
				continue
			}
			if n.Type() != "function_item" {
				continue
			}
			id := n.ChildByFieldName("name")
			if id.IsNull() || id.Content(src) != name || int(id.StartPoint().Row)+1 != line {
				continue
			}
			for j := uint32(0); j < n.NamedChildCount(); j++ {
				v := n.NamedChild(j)
				if v.Type() == "visibility_modifier" && strings.TrimSpace(v.Content(src)) == "pub" {
					return true
				}
			}
		}
		return false
	}
	return find(root)
}

func rustPublicExportModule(graph rustModuleGraph, module []string, source func(string) (string, bool, error), cfg map[string]bool) (bool, error) {
	return rustPublicModulePathFrom(graph, module, 0, source, cfg)
}

func rustPublicModulePathFrom(graph rustModuleGraph, module []string, start int, source func(string) (string, bool, error), cfg map[string]bool) (bool, error) {
	for i, part := range module {
		if i < start {
			continue
		}
		parent := module[:i]
		file := ""
		var base []string
		for candidate, path := range graph.modules {
			if len(path) > len(parent) {
				continue
			}
			match := true
			for j := range path {
				if path[j] != parent[j] {
					match = false
					break
				}
			}
			if !match {
				continue
			}
			if file == "" || len(path) > len(base) {
				file = candidate
				base = path
			} else if len(path) == len(base) {
				return false, nil
			}
		}
		if file == "" {
			return false, nil
		}
		text, complete, err := source(file)
		if err != nil {
			return false, err
		}
		if !complete {
			return false, nil
		}
		src := []byte(text)
		tree, err := parse.Parse("rust", src)
		if err != nil {
			return false, nil
		}
		root := tree.RootNode()
		if root.HasError() {
			tree.Close()
			return false, nil
		}
		scope := root
		valid := true
		for _, segment := range parent[len(base):] {
			found := false
			for j := uint32(0); j < scope.NamedChildCount(); j++ {
				n := scope.NamedChild(j)
				id := n.ChildByFieldName("name")
				if n.Type() == "mod_item" && !id.IsNull() && id.Content(src) == segment {
					body := n.ChildByFieldName("body")
					if !body.IsNull() {
						scope = body
						found = true
						break
					}
				}
			}
			if !found {
				valid = false
				break
			}
		}
		found := false
		if valid {
			for j := uint32(0); j < scope.NamedChildCount(); j++ {
				n := scope.NamedChild(j)
				if n.Type() != "mod_item" {
					continue
				}
				id := n.ChildByFieldName("name")
				if id.IsNull() || id.Content(src) != part {
					continue
				}
				public := false
				for k := uint32(0); k < n.NamedChildCount(); k++ {
					v := n.NamedChild(k)
					if v.Type() == "visibility_modifier" && strings.TrimSpace(v.Content(src)) == "pub" {
						public = true
					}
				}
				point := id.StartPoint()
				active, _, parsed := rustFilterConditionalCalls(text, map[int][]int{int(point.Row): {int(point.Column) + 1}}, graph.features, graph.known, cfg)
				if public && parsed && len(active[int(point.Row)]) > 0 {
					found = true
				}
				break
			}
		}
		tree.Close()
		if !found {
			return false, nil
		}
	}
	return true, nil
}

// rustReachableReexports applies a deterministic breadth-first traversal so a
// bounded result has the same members on every page of a query.
func rustReachableReexports(target string, edges map[string]string, ambiguous map[string]bool, graph rustModuleGraph, source func(string) (string, bool, error), cfg map[string]bool) (map[string]bool, bool, error) {
	reachable := map[string]bool{target: true}
	queue := []string{target}
	keys := make([]string, 0, len(edges))
	for exported := range edges {
		keys = append(keys, exported)
	}
	sort.Strings(keys)
	maxSegments := len(strings.Split(target, "::")) + len(edges) + 1
	limited := false
	for cursor := 0; cursor < len(queue); cursor++ {
		current := queue[cursor]
		for _, exported := range keys {
			imported := edges[exported]
			glob := exported == "*" || strings.HasSuffix(exported, "::*")
			var candidate string
			if glob {
				prefix := strings.TrimSuffix(imported, "::*")
				if !strings.HasPrefix(current, prefix+"::") {
					continue
				}
				suffix := strings.TrimPrefix(current, prefix+"::")
				suffixParts := strings.Split(suffix, "::")
				if len(suffixParts) > 1 {
					modulePath := append(strings.Split(prefix, "::"), suffixParts[:len(suffixParts)-1]...)
					public, err := rustPublicModulePathFrom(graph, modulePath, len(strings.Split(prefix, "::")), source, cfg)
					if err != nil {
						return nil, limited, err
					}
					if !public {
						limited = true
						continue
					}
				}
				dest := strings.TrimSuffix(exported, "*")
				first := strings.SplitN(suffix, "::", 2)[0]
				if _, explicit := edges[dest+first]; explicit || ambiguous[dest+first] {
					continue
				}
				candidate = dest + suffix
			} else if current == imported {
				candidate = exported
			} else if strings.HasPrefix(current, imported+"::") {
				candidate = exported + strings.TrimPrefix(current, imported)
			}
			if candidate == "" || reachable[candidate] {
				continue
			}
			if len(strings.Split(candidate, "::")) > maxSegments || len(reachable) >= 4096 {
				limited = true
				continue
			}
			reachable[candidate] = true
			queue = append(queue, candidate)
		}
	}
	return reachable, limited, nil
}
