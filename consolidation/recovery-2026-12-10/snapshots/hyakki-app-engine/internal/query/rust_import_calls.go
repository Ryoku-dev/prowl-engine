package query

import (
	"path"
	"strings"

	sitter "github.com/alexaandru/go-tree-sitter-bare"
	"github.com/neur0map/prowl/internal/parse"
)

// rustImportAliasCallPositions finds direct calls through explicit crate-local
// aliases. Paths are candidates: cfg attributes and Cargo targets can change
// which module is active, and any uncertain binding suppresses the alias.
func rustImportAliasCallPositions(callerFile, source, targetFile, targetName string) map[string]map[int]map[int]bool {
	if !strings.HasSuffix(callerFile, ".rs") || !strings.HasSuffix(targetFile, ".rs") {
		return nil
	}
	srcDir := func(file string) string {
		file = path.Clean(file)
		if strings.HasPrefix(file, "src/") {
			return "src"
		}
		if i := strings.LastIndex(file, "/src/"); i >= 0 {
			return file[:i+4]
		}
		return ""
	}
	rootDir := srcDir(targetFile)
	if rootDir == "" || srcDir(callerFile) != rootDir {
		return nil
	}
	callerRelative := strings.TrimPrefix(path.Clean(callerFile), rootDir+"/")
	targetRelative := strings.TrimPrefix(path.Clean(targetFile), rootDir+"/")
	// Binary targets have independent crate roots; their module layout cannot
	// be inferred from src-relative paths alone.
	sameBinaryRoot := callerRelative == targetRelative && rustBinaryRoot(callerRelative)
	if ((strings.HasPrefix(callerRelative, "bin/") || strings.HasPrefix(targetRelative, "bin/")) && !sameBinaryRoot) ||
		(callerRelative == "main.rs" && targetRelative == "lib.rs") ||
		(callerRelative == "lib.rs" && targetRelative == "main.rs") {
		return nil
	}
	modulePath := func(file string) []string {
		relative := strings.TrimPrefix(path.Clean(file), rootDir+"/")
		if relative == "lib.rs" || relative == "main.rs" || rustBinaryRoot(relative) {
			return nil
		}
		if strings.HasSuffix(relative, "/mod.rs") {
			relative = strings.TrimSuffix(relative, "/mod.rs")
		} else {
			relative = strings.TrimSuffix(relative, ".rs")
		}
		return strings.Split(relative, "/")
	}
	return rustImportAliasCallPositionsForModules(source, targetName, modulePath(callerFile), modulePath(targetFile))
}

func rustImportAliasCallPositionsForModules(source, targetName string, callerModule, targetModule []string) map[string]map[int]map[int]bool {
	return rustImportAliasCallPositionsForModulesWithFeatures(source, targetName, callerModule, targetModule, nil, false)
}

func rustImportAliasCallPositionsForModulesWithFeatures(source, targetName string, callerModule, targetModule, features []string, known bool, cfgs ...map[string]bool) map[string]map[int]map[int]bool {
	return rustImportAliasCallsFromCrate(source, targetName, callerModule, targetModule, features, known, "", cfgs...)
}

func rustImportAliasCallsFromCrate(source, targetName string, callerModule, targetModule, features []string, known bool, externalCrate string, cfgs ...map[string]bool) map[string]map[int]map[int]bool {
	enabled := map[string]bool{}
	for _, feature := range features {
		enabled[feature] = true
	}
	target := strings.Join(append(append([]string(nil), targetModule...), targetName), "::")
	resolve := func(importPath string) string {
		parts := strings.Split(importPath, "::")
		if len(parts) < 2 {
			return ""
		}
		var resolved []string
		if externalCrate != "" && parts[0] != externalCrate {
			return ""
		}
		switch parts[0] {
		case "crate":
		case "self", "super":
			resolved = append(resolved, callerModule...)
		default:
			if externalCrate == "" || parts[0] != externalCrate {
				return ""
			}
		}
		for i, part := range parts {
			if i == 0 && (part == "crate" || part == "self" || part == externalCrate) {
				continue
			}
			if part == "super" {
				if len(resolved) == 0 {
					return ""
				}
				resolved = resolved[:len(resolved)-1]
			} else if part == "" || part == "crate" || part == "self" {
				return ""
			} else {
				resolved = append(resolved, part)
			}
		}
		return strings.Join(resolved, "::")
	}
	src := []byte(source)
	tree, err := parse.Parse("rust", src)
	if err != nil {
		return nil
	}
	defer tree.Close()
	root := tree.RootNode()
	if root.HasError() {
		return nil
	}
	type binding struct {
		start     uint
		ambiguous bool
		positions map[int]map[int]bool
	}
	bindings := map[string]*binding{}
	globCount := 0
	var globBinding *binding
	var visitUse func(sitter.Node, string)
	visitUse = func(n sitter.Node, prefix string) {
		switch n.Type() {
		case "scoped_use_list":
			p := n.ChildByFieldName("path")
			list := n.ChildByFieldName("list")
			if p.IsNull() || list.IsNull() {
				return
			}
			visitUse(list, prefix+p.Content(src)+"::")
		case "use_list":
			for i := uint32(0); i < n.NamedChildCount(); i++ {
				visitUse(n.NamedChild(i), prefix)
			}
		case "use_wildcard":
			globCount++
			p := prefix + n.Content(src)
			if !strings.HasSuffix(p, "::*") || resolve(strings.TrimSuffix(p, "*")+targetName) != target {
				return
			}
			globBinding = &binding{start: n.StartByte(), positions: map[int]map[int]bool{}}
			if bindings[targetName] != nil {
				bindings[targetName].ambiguous = true
			} else {
				bindings[targetName] = globBinding
			}
		case "use_as_clause":
			p, a := n.ChildByFieldName("path"), n.ChildByFieldName("alias")
			if p.IsNull() || a.IsNull() || a.Type() != "identifier" || resolve(prefix+p.Content(src)) != target {
				return
			}
			name := a.Content(src)
			if bindings[name] != nil {
				bindings[name].ambiguous = true
			} else {
				bindings[name] = &binding{start: a.StartByte(), positions: map[int]map[int]bool{}}
			}
		}
	}
	attributed := false
	uncertainAttribute := false
	for i := uint32(0); i < root.NamedChildCount(); i++ {
		n := root.NamedChild(i)
		if n.Type() == "attribute_item" {
			attribute := n.Content(src)
			if expanded, cfgAttr, determined := rustExpandCfgAttr(attribute, enabled, known, cfgs...); cfgAttr {
				if !determined {
					attributed = true
					uncertainAttribute = true
					continue
				}
				if expanded == "" {
					continue
				}
				attribute = expanded
			}
			if recognized, active, determined := rustCfgFeatureValue(attribute, enabled, known, cfgs...); recognized {
				if !determined || !active {
					attributed = true
					uncertainAttribute = uncertainAttribute || !determined
				}
				continue
			}
			attributed = true
			uncertainAttribute = true
			continue
		}
		if n.Type() == "line_comment" || n.Type() == "block_comment" {
			continue
		}
		if n.Type() == "use_declaration" {
			if !attributed {
				visitUse(n.ChildByFieldName("argument"), "")
			} else if uncertainAttribute && (strings.Contains(n.Content(src), "*") || strings.Contains(n.Content(src), targetName)) {
				globCount++
			}
		}
		attributed = false
		uncertainAttribute = false
	}
	if globBinding != nil && globCount > 1 {
		globBinding.ambiguous = true
	}
	scoped := map[string]map[int]map[int]bool{}
	for i := uint32(0); i < root.NamedChildCount(); i++ {
		item := root.NamedChild(i)
		if item.Type() != "mod_item" {
			continue
		}
		name, body := item.ChildByFieldName("name"), item.ChildByFieldName("body")
		if name.IsNull() || body.IsNull() {
			continue
		}
		start, end := int(body.StartByte()), int(body.EndByte())
		if end-start < 2 {
			continue
		}
		masked := make([]byte, len(src))
		for j, b := range src {
			if b == '\n' || b == '\r' {
				masked[j] = b
			} else {
				masked[j] = ' '
			}
		}
		copy(masked[start+1:end-1], src[start+1:end-1])
		module := append(append([]string(nil), callerModule...), name.Content(src))
		nested := rustImportAliasCallsFromCrate(string(masked), targetName, module, targetModule, features, known, externalCrate, cfgs...)
		for alias, rows := range nested {
			positions := map[int][]int{}
			for row, cols := range rows {
				for col := range cols {
					positions[row] = append(positions[row], col)
				}
			}
			var cfg map[string]bool
			if len(cfgs) > 0 {
				cfg = cfgs[0]
			}
			active, _, ok := rustFilterConditionalCalls(source, positions, features, known, cfg)
			if !ok {
				continue
			}
			for row, cols := range active {
				for _, col := range cols {
					if scoped[alias] == nil {
						scoped[alias] = map[int]map[int]bool{}
					}
					if scoped[alias][row] == nil {
						scoped[alias][row] = map[int]bool{}
					}
					scoped[alias][row][col] = true
				}
			}
		}
	}
	var walk func(sitter.Node, sitter.Node)
	walk = func(n, parent sitter.Node) {
		if n.Type() == "mod_item" && !n.ChildByFieldName("body").IsNull() {
			return
		}
		if n.Type() == "identifier" {
			if b := bindings[n.Content(src)]; b != nil && n.StartByte() != b.start {
				if parent.Type() == "call_expression" && parent.ChildByFieldName("function").StartByte() == n.StartByte() {
					point := n.StartPoint()
					row, col := int(point.Row), int(point.Column)+1
					if b.positions[row] == nil {
						b.positions[row] = map[int]bool{}
					}
					b.positions[row][col] = true
				} else {
					b.ambiguous = true
				}
			}
		}
		blocked := false
		for i := uint32(0); i < n.NamedChildCount(); i++ {
			child := n.NamedChild(i)
			if child.Type() == "attribute_item" {
				attribute := child.Content(src)
				if expanded, cfgAttr, determined := rustExpandCfgAttr(attribute, enabled, known, cfgs...); cfgAttr {
					if !determined {
						blocked = true
						continue
					}
					if expanded == "" {
						continue
					}
					attribute = expanded
				}
				if recognized, active, determined := rustCfgFeatureValue(attribute, enabled, known, cfgs...); recognized {
					if !determined || !active {
						blocked = true
					}
				} else if rustConditionalAttribute.MatchString(attribute) {
					blocked = true
				}
				continue
			}
			if child.Type() == "line_comment" || child.Type() == "block_comment" {
				continue
			}
			if !blocked {
				walk(child, n)
			}
			blocked = false
		}
	}
	walk(root, sitter.Node{})
	result := scoped
	for name, b := range bindings {
		if !b.ambiguous && len(b.positions) > 0 {
			if result[name] == nil {
				result[name] = b.positions
			} else {
				for row, cols := range b.positions {
					if result[name][row] == nil {
						result[name][row] = map[int]bool{}
					}
					for col := range cols {
						result[name][row][col] = true
					}
				}
			}
		}
	}
	return result
}

func rustBinaryRoot(relative string) bool {
	if !strings.HasPrefix(relative, "bin/") {
		return false
	}
	parts := strings.Split(relative, "/")
	return (len(parts) == 2 && strings.HasSuffix(parts[1], ".rs")) ||
		(len(parts) == 3 && parts[2] == "main.rs")
}

func rustAliasPositionsEqual(a, b map[string]map[int]map[int]bool) bool {
	if len(a) != len(b) {
		return false
	}
	for name, rows := range a {
		otherRows, ok := b[name]
		if !ok || len(rows) != len(otherRows) {
			return false
		}
		for row, cols := range rows {
			otherCols, ok := otherRows[row]
			if !ok || len(cols) != len(otherCols) {
				return false
			}
			for col, value := range cols {
				if otherCols[col] != value {
					return false
				}
			}
		}
	}
	return true
}

func rustTopLevelFunction(source, name string, line int) bool {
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
		n := root.NamedChild(i)
		if n.Type() != "function_item" {
			continue
		}
		id := n.ChildByFieldName("name")
		if !id.IsNull() && id.Content(src) == name && int(id.StartPoint().Row)+1 == line {
			return true
		}
	}
	return false
}

// rustFunctionModule finds the inline-module path of a function at the indexed line.
// Functions nested in impls or blocks are intentionally excluded.
func rustFunctionModule(source, name string, line int) ([]string, int, bool) {
	src := []byte(source)
	tree, err := parse.Parse("rust", src)
	if err != nil {
		return nil, 0, false
	}
	defer tree.Close()
	root := tree.RootNode()
	if root.HasError() {
		return nil, 0, false
	}
	var result []string
	col, matches := 0, 0
	var walk func(sitter.Node, []string)
	walk = func(container sitter.Node, module []string) {
		for i := uint32(0); i < container.NamedChildCount(); i++ {
			n := container.NamedChild(i)
			if n.Type() == "function_item" {
				id := n.ChildByFieldName("name")
				if !id.IsNull() && id.Content(src) == name && int(id.StartPoint().Row)+1 == line {
					result = append([]string(nil), module...)
					col = int(id.StartPoint().Column) + 1
					matches++
				}
			} else if n.Type() == "mod_item" {
				id, body := n.ChildByFieldName("name"), n.ChildByFieldName("body")
				if !id.IsNull() && !body.IsNull() {
					walk(body, append(append([]string(nil), module...), id.Content(src)))
				}
			}
		}
	}
	walk(root, nil)
	return result, col, matches == 1
}
