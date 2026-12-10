package query

import (
	"path"
	"regexp"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"
	sitter "github.com/alexaandru/go-tree-sitter-bare"
	"github.com/neur0map/prowl/internal/parse"
)

var rustPathAttribute = regexp.MustCompile(`(?s)^#\s*\[\s*path\s*=\s*(.*?)\s*\]$`)
var rustConditionalAttribute = regexp.MustCompile(`^#!?\s*\[\s*cfg(?:_attr)?\s*\(`)

const rustConditionalGraph = "\x00conditional"

func rustPathLiteral(literal string) (string, bool) {
	if strings.HasPrefix(literal, "\"") {
		value, err := strconv.Unquote(literal)
		return value, err == nil
	}
	if !strings.HasPrefix(literal, "r") {
		return "", false
	}
	i := 1
	for i < len(literal) && literal[i] == '#' {
		i++
	}
	if i-1 > 255 || i >= len(literal) || literal[i] != '"' {
		return "", false
	}
	delimiter := "\"" + strings.Repeat("#", i-1)
	if len(literal) < i+1+len(delimiter) || !strings.HasSuffix(literal, delimiter) {
		return "", false
	}
	value := literal[i+1 : len(literal)-len(delimiter)]
	return value, !strings.Contains(value, delimiter)
}

// rustBinaryModules derives unconditional external module declarations.
func rustBinaryModules(files []string, target string, source func(string) (string, bool, error)) (map[string][]map[string][]string, error) {
	return rustBinaryModulesWithFeatures(files, target, source, nil, false)
}

func rustBinaryModulesWithFeatures(files []string, target string, source func(string) (string, bool, error), features []string, known bool) (map[string][]map[string][]string, error) {
	graphs, err := rustBinaryModulesWithPackageFeatures(files, target, source, features, known, nil)
	if err != nil {
		return nil, err
	}
	result := map[string][]map[string][]string{}
	for file, entries := range graphs {
		result[file] = nil
		for _, entry := range entries {
			result[file] = append(result[file], entry.modules)
		}
	}
	return result, nil
}

type rustModuleGraph struct {
	modules     map[string][]string
	features    []string
	known       bool
	manifest    string
	root        string
	library     bool
	libraryName string
}

func rustBinaryModulesWithPackageFeatures(files []string, target string, source func(string) (string, bool, error), features []string, known bool, packageFeatures map[string][]string, cfgs ...map[string]bool) (map[string][]rustModuleGraph, error) {
	targetWithSlash := "/" + target
	srcIndex := strings.LastIndex(targetWithSlash, "/src/")
	srcRoot := ""
	if srcIndex >= 0 {
		srcRoot = strings.TrimPrefix(targetWithSlash[:srcIndex+len("/src/")], "/")
	}
	if known && srcRoot == "" {
		manifests := 0
		for _, file := range files {
			if path.Base(file) == "Cargo.toml" {
				manifests++
			}
		}
		if manifests > 1 {
			known = false
		}
	}
	exists := make(map[string]bool, len(files))
	for _, file := range files {
		exists[file] = true
	}
	type cargoTarget struct {
		Path             string   `toml:"path"`
		Name             string   `toml:"name"`
		RequiredFeatures []string `toml:"required-features"`
	}
	type manifest struct {
		Package *struct {
			Name         string `toml:"name"`
			AutoBins     *bool  `toml:"autobins"`
			AutoExamples *bool  `toml:"autoexamples"`
			AutoTests    *bool  `toml:"autotests"`
			AutoBenches  *bool  `toml:"autobenches"`
		} `toml:"package"`
		Lib      cargoTarget   `toml:"lib"`
		Bins     []cargoTarget `toml:"bin"`
		Examples []cargoTarget `toml:"example"`
		Tests    []cargoTarget `toml:"test"`
		Benches  []cargoTarget `toml:"bench"`
	}
	customRoots := map[string]bool{}
	gatedRoots := map[string]bool{}
	customLib := map[string]bool{}
	disabledBins := map[string]bool{}
	rootManifests := map[string]string{}
	libraryRoots := map[string]string{}
	libraryNames := map[string]string{}
	ambiguousRoots := map[string]bool{}
	type featureContext struct {
		features []string
		known    bool
	}
	contexts := map[string]featureContext{}
	graphs := map[string][]rustModuleGraph{}
	for _, file := range files {
		if path.Base(file) != "Cargo.toml" {
			continue
		}
		dir := path.Dir(file)
		if srcRoot != "" && path.Join(dir, "src")+"/" != srcRoot {
			continue
		}
		content, complete, err := source(file)
		if err != nil {
			return nil, err
		}
		if !complete {
			graphs[rustConditionalGraph] = nil
			continue
		}
		var cargo manifest
		if _, err := toml.Decode(content, &cargo); err != nil {
			graphs[rustConditionalGraph] = nil
			continue
		}
		if cargo.Package == nil {
			continue
		}
		manifestFeatures, manifestKnown := features, known
		if packageFeatures != nil {
			manifestFeatures, manifestKnown = packageFeatures[file]
		}
		contexts[file] = featureContext{manifestFeatures, manifestKnown}
		libPath := cargo.Lib.Path
		if libPath == "" {
			libPath = "src/lib.rs"
		}
		libRoot := path.Join(dir, libPath)
		if !path.IsAbs(libPath) && libRoot != ".." && !strings.HasPrefix(libRoot, "../") && exists[libRoot] {
			libraryRoots[file] = libRoot
			name := cargo.Lib.Name
			if name == "" {
				name = strings.ReplaceAll(cargo.Package.Name, "-", "_")
			}
			libraryNames[file] = name
		}
		manifestEnabled := map[string]bool{}
		for _, feature := range manifestFeatures {
			manifestEnabled[feature] = true
		}
		// Presence of a package manifest makes the target graph authoritative,
		// even when all targets are gated or absent from the index.
		graphs[""] = nil
		if cargo.Lib.Path != "" {
			customLib[dir] = true
		}
		if cargo.Package.AutoBins != nil && !*cargo.Package.AutoBins {
			disabledBins[dir] = true
		}
		// Cargo discovers flat files and directory/main.rs target roots.
		for _, group := range []struct {
			directory string
			enabled   *bool
		}{{"examples", cargo.Package.AutoExamples}, {"tests", cargo.Package.AutoTests}, {"benches", cargo.Package.AutoBenches}} {
			if group.enabled != nil && !*group.enabled {
				continue
			}
			prefix := path.Join(dir, group.directory) + "/"
			for _, candidate := range files {
				if !strings.HasPrefix(candidate, prefix) {
					continue
				}
				rel := strings.TrimPrefix(candidate, prefix)
				parts := strings.Split(rel, "/")
				if (len(parts) == 1 && strings.HasSuffix(parts[0], ".rs")) || (len(parts) == 2 && parts[1] == "main.rs") {
					customRoots[candidate] = true
					rootManifests[candidate] = file
				}
			}
		}
		targets := append([]cargoTarget{cargo.Lib}, cargo.Bins...)
		targets = append(targets, cargo.Examples...)
		targets = append(targets, cargo.Tests...)
		targets = append(targets, cargo.Benches...)
		for targetIndex, target := range targets {
			var paths []string
			if target.Path != "" {
				paths = append(paths, target.Path)
			} else if targetIndex > 0 && target.Name != "" {
				directory := "src/bin"
				switch {
				case targetIndex <= len(cargo.Bins):
					if target.Name == cargo.Package.Name {
						paths = append(paths, "src/main.rs")
					}
				case targetIndex <= len(cargo.Bins)+len(cargo.Examples):
					directory = "examples"
				case targetIndex <= len(cargo.Bins)+len(cargo.Examples)+len(cargo.Tests):
					directory = "tests"
				default:
					directory = "benches"
				}
				paths = append(paths, path.Join(directory, target.Name+".rs"), path.Join(directory, target.Name, "main.rs"))
			}
			for _, targetPath := range paths {
				if path.IsAbs(targetPath) || strings.ContainsAny(targetPath, "\\\x00") {
					continue
				}
				root := path.Join(dir, targetPath)
				if root != ".." && !strings.HasPrefix(root, "../") && strings.HasSuffix(root, ".rs") && exists[root] {
					if previous, ok := rootManifests[root]; ok && previous != file {
						ambiguousRoots[root] = true
					}
					rootManifests[root] = file
					if targetIndex > 0 && len(target.RequiredFeatures) > 0 {
						active := manifestKnown
						for _, feature := range target.RequiredFeatures {
							if !manifestEnabled[feature] {
								active = false
							}
						}
						if active {
							customRoots[root] = true
						} else {
							delete(customRoots, root)
							gatedRoots[root] = true
						}
						if !manifestKnown {
							graphs[rustConditionalGraph] = nil
						}
					} else {
						customRoots[root] = true
					}
				}
			}
		}
	}
	for _, root := range files {
		if !strings.HasSuffix(root, ".rs") {
			continue
		}
		if gatedRoots[root] && !customRoots[root] {
			continue
		}
		if srcRoot != "" && !strings.HasPrefix(root, srcRoot) && !customRoots[root] {
			continue
		}
		marker := "/src/"
		candidate := "/" + root
		i := strings.LastIndex(candidate, marker)
		relative := ""
		packageDir := ""
		if i >= 0 {
			relative = candidate[i+len(marker):]
			packageDir = strings.TrimPrefix(candidate[:i], "/")
			if packageDir == "" {
				packageDir = "."
			}
		}
		standard := relative == "lib.rs" && !customLib[packageDir] || (relative == "main.rs" || rustBinaryRoot(relative)) && !disabledBins[packageDir]
		if !standard && !customRoots[root] {
			continue
		}
		graphs[""] = nil
		if ambiguousRoots[root] {
			graphs[rustConditionalGraph] = nil
			continue
		}
		manifestFile := rootManifests[root]
		if manifestFile == "" && packageDir != "" {
			manifestFile = path.Join(packageDir, "Cargo.toml")
		}
		context := featureContext{features, known}
		if packageFeatures != nil {
			context = featureContext{}
		}
		if selected, ok := contexts[manifestFile]; ok {
			context = selected
		}
		enabled := map[string]bool{}
		for _, feature := range context.features {
			enabled[feature] = true
		}
		known := context.known
		moduleFiles := map[string][]string{}
		visited := map[string]string{}
		ambiguous := false
		var visit func(string, []string, bool) error
		visit = func(file string, module []string, isRoot bool) error {
			moduleKey := strings.Join(module, "::")
			if previous, ok := visited[file]; ok {
				if previous != moduleKey {
					ambiguous = true
				}
				return nil
			}
			visited[file] = moduleKey
			moduleFiles[file] = append([]string(nil), module...)
			content, complete, err := source(file)
			if err != nil || !complete {
				if err == nil {
					graphs[rustConditionalGraph] = nil
				}
				return err
			}
			src := []byte(content)
			tree, err := parse.Parse("rust", src)
			if err != nil {
				graphs[rustConditionalGraph] = nil
				return nil
			}
			defer tree.Close()
			node := tree.RootNode()
			if node.HasError() {
				graphs[rustConditionalGraph] = nil
				return nil
			}
			var findUnknownCfg func(sitter.Node)
			findUnknownCfg = func(n sitter.Node) {
				if n.Type() == "attribute_item" || n.Type() == "inner_attribute_item" {
					attr := n.Content(src)
					if expanded, cfgAttr, determined := rustExpandCfgAttr(attr, enabled, known, cfgs...); cfgAttr {
						if !determined {
							graphs[rustConditionalGraph] = nil
							return
						}
						attr = expanded
					}
					if recognized, _, determined := rustCfgFeatureValue(attr, enabled, known, cfgs...); (recognized && !determined) || (!recognized && rustConditionalAttribute.MatchString(attr)) {
						graphs[rustConditionalGraph] = nil
					}
				}
				for i := uint32(0); i < n.NamedChildCount(); i++ {
					findUnknownCfg(n.NamedChild(i))
				}
			}
			findUnknownCfg(node)
			for j := uint32(0); j < node.NamedChildCount(); j++ {
				if node.NamedChild(j).Type() == "inner_attribute_item" {
					attr := node.NamedChild(j).Content(src)
					if expanded, cfgAttr, determined := rustExpandCfgAttr(attr, enabled, known, cfgs...); cfgAttr {
						if !determined {
							graphs[rustConditionalGraph] = nil
							delete(moduleFiles, file)
							return nil
						}
						attr = expanded
					}
					if recognized, active, determined := rustCfgFeatureValue(attr, enabled, known, cfgs...); recognized {
						if !determined {
							graphs[rustConditionalGraph] = nil
						}
						if !determined || !active {
							delete(moduleFiles, file)
							return nil
						}
					} else if rustConditionalAttribute.MatchString(attr) {
						graphs[rustConditionalGraph] = nil
						delete(moduleFiles, file)
						return nil
					}
				}
			}
			dir := path.Dir(file)
			if !isRoot && path.Base(file) != "mod.rs" {
				dir = path.Join(dir, strings.TrimSuffix(path.Base(file), ".rs"))
			}
			var visitItems func(sitter.Node, []string, string, string) error
			visitItems = func(node sitter.Node, module []string, dir, customBase string) error {
				attributed := false
				attributePath := ""
				for j := uint32(0); j < node.NamedChildCount(); j++ {
					item := node.NamedChild(j)
					if item.Type() == "expression_statement" && item.NamedChildCount() == 1 && item.NamedChild(0).Type() == "macro_invocation" {
						item = item.NamedChild(0)
					}
					if item.Type() == "macro_invocation" {
						graphs[rustConditionalGraph] = nil
					}
					if item.Type() == "mod_item" && !item.ChildByFieldName("body").IsNull() {
						graphs[rustConditionalGraph] = nil
					}
					if item.Type() == "attribute_item" {
						attribute := item.Content(src)
						if expanded, cfgAttr, determined := rustExpandCfgAttr(attribute, enabled, known, cfgs...); cfgAttr {
							if !determined {
								graphs[rustConditionalGraph] = nil
								attributed = true
								continue
							}
							if expanded == "" {
								continue
							}
							attribute = expanded
						}
						if recognized, active, determined := rustCfgFeatureValue(attribute, enabled, known, cfgs...); recognized {
							if !determined {
								graphs[rustConditionalGraph] = nil
							}
							if !determined || !active {
								attributed = true
							}
							continue
						}
						if rustConditionalAttribute.MatchString(attribute) {
							graphs[rustConditionalGraph] = nil
						}
						matches := rustPathAttribute.FindStringSubmatch(attribute)
						if len(matches) != 2 || attributed || attributePath != "" {
							attributed = true
						} else if value, ok := rustPathLiteral(matches[1]); ok && value != "" && !path.IsAbs(value) && !strings.ContainsAny(value, "\\\x00") {
							attributePath = value
						} else {
							attributed = true
						}
						continue
					}
					if item.Type() == "line_comment" || item.Type() == "block_comment" {
						continue
					}
					if item.Type() == "mod_item" && !attributed {
						name := item.ChildByFieldName("name")
						if !name.IsNull() {
							part := name.Content(src)
							body := item.ChildByFieldName("body")
							if !body.IsNull() {
								if attributePath == "" {
									childDir := path.Join(dir, part)
									if err := visitItems(body, append(append([]string(nil), module...), part), childDir, childDir); err != nil {
										return err
									}
								}
								attributed = false
								attributePath = ""
								continue
							}
							flat, nested := path.Join(dir, part+".rs"), path.Join(dir, part, "mod.rs")
							child, customPath := "", attributePath != ""
							if customPath {
								candidate := path.Join(customBase, attributePath)
								if candidate != ".." && !strings.HasPrefix(candidate, "../") && exists[candidate] {
									child = candidate
								}
							} else if exists[flat] != exists[nested] {
								child = flat
								if exists[nested] {
									child = nested
								}
							}
							if child != "" {
								if err := visit(child, append(append([]string(nil), module...), part), customPath); err != nil {
									return err
								}
							}
						}
					}
					attributed = false
					attributePath = ""
				}
				return nil
			}
			if err := visitItems(node, module, dir, path.Dir(file)); err != nil {
				return err
			}
			return nil
		}
		if err := visit(root, nil, true); err != nil {
			return nil, err
		}
		if ambiguous {
			graphs[rustConditionalGraph] = nil
			continue
		}
		for file := range moduleFiles {
			graphs[file] = append(graphs[file], rustModuleGraph{modules: moduleFiles, features: context.features, known: context.known, manifest: manifestFile, root: root, library: root == libraryRoots[manifestFile], libraryName: libraryNames[manifestFile]})
		}
	}
	return graphs, nil
}
