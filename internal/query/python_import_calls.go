package query

import (
	"path"
	"slices"
	"sort"
	"strings"

	sitter "github.com/alexaandru/go-tree-sitter-bare"
	"github.com/neur0map/prowl/internal/parse"
)

func pythonTopLevelFunction(source, name string, line int) bool {
	src := []byte(source)
	tree, err := parse.Parse("python", src)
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
		if n.Type() == "decorated_definition" {
			n = n.ChildByFieldName("definition")
		}
		if n.Type() == "function_definition" {
			id := n.ChildByFieldName("name")
			if !id.IsNull() && id.Content(src) == name && int(id.StartPoint().Row)+1 == line {
				return true
			}
		}
	}
	return false
}

// pythonImportAliasCalls finds direct calls through module-level from-import aliases.
// The source must be the complete, current indexed file; results are candidates
// because Python's import path and runtime bindings can be changed dynamically.
func pythonImportAliasCalls(callerFile, source, targetFile, targetName string) map[int][]string {
	positions := pythonImportAliasCallPositions(callerFile, source, targetFile, targetName)
	var out map[int][]string
	for name, lines := range positions {
		for line := range lines {
			if out == nil {
				out = map[int][]string{}
			}
			out[line] = append(out[line], name)
		}
	}
	for line := range out {
		sort.Strings(out[line])
		out[line] = slices.Compact(out[line])
	}
	return out
}

// The returned positions use zero-based lines and one-based byte columns.
func pythonImportAliasCallPositions(callerFile, source, targetFile, targetName string) map[string]map[int]map[int]bool {
	if !(strings.HasSuffix(callerFile, ".py") || strings.HasSuffix(callerFile, ".pyw")) || !strings.HasSuffix(targetFile, ".py") {
		return nil
	}
	src := []byte(source)
	tree, err := parse.Parse("python", src)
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
		calls     map[uint]sitter.Node
		ambiguous bool
	}
	bindings := map[string]*binding{}
	for i := uint32(0); i < root.NamedChildCount(); i++ {
		statement := root.NamedChild(i)
		if statement.Type() != "import_from_statement" {
			continue
		}
		module := statement.ChildByFieldName("module_name")
		if module.IsNull() || !pythonModuleMatches(callerFile, module.Content(src), targetFile) {
			continue
		}
		for j := uint32(0); j < statement.NamedChildCount(); j++ {
			entry := statement.NamedChild(j)
			if entry.Type() != "aliased_import" {
				continue
			}
			name, alias := entry.ChildByFieldName("name"), entry.ChildByFieldName("alias")
			if name.IsNull() || alias.IsNull() || name.Content(src) != targetName || alias.Type() != "identifier" {
				continue
			}
			spelling := alias.Content(src)
			if _, exists := bindings[spelling]; exists {
				bindings[spelling].ambiguous = true
				continue
			}
			bindings[spelling] = &binding{start: alias.StartByte(), calls: map[uint]sitter.Node{}}
		}
	}
	if len(bindings) == 0 {
		return nil
	}
	var findCalls func(sitter.Node)
	findCalls = func(n sitter.Node) {
		if n.Type() == "call" {
			fn := n.ChildByFieldName("function")
			for !fn.IsNull() && fn.Type() == "parenthesized_expression" && fn.NamedChildCount() == 1 {
				fn = fn.NamedChild(0)
			}
			if !fn.IsNull() && fn.Type() == "identifier" {
				if b := bindings[fn.Content(src)]; b != nil {
					b.calls[fn.StartByte()] = fn
				}
			}
		}
		for i := uint32(0); i < n.NamedChildCount(); i++ {
			findCalls(n.NamedChild(i))
		}
	}
	findCalls(root)
	type scopeKey struct {
		start, end uint
		kind       string
	}
	key := func(n sitter.Node) scopeKey { return scopeKey{n.StartByte(), n.EndByte(), n.Type()} }
	isScope := func(n sitter.Node) bool {
		switch n.Type() {
		case "module", "function_definition", "lambda", "class_definition", "list_comprehension", "set_comprehension", "dictionary_comprehension", "generator_expression":
			return true
		}
		return false
	}
	contains := func(container, node sitter.Node) bool {
		return !container.IsNull() && container.StartByte() <= node.StartByte() && node.EndByte() <= container.EndByte()
	}
	bindingScopes := map[string]map[scopeKey]bool{}
	var checkUses func(sitter.Node)
	checkUses = func(n sitter.Node) {
		if n.Type() == "identifier" {
			if b := bindings[n.Content(src)]; b != nil && n.StartByte() != b.start {
				if _, ok := b.calls[n.StartByte()]; !ok && pythonMayBindIdentifier(n) {
					for scope := n.Parent(); !scope.IsNull(); scope = scope.Parent() {
						if !isScope(scope) {
							continue
						}
						// A function or class name binds in the enclosing scope.
						if (scope.Type() == "function_definition" || scope.Type() == "class_definition") && contains(scope.ChildByFieldName("name"), n) {
							continue
						}
						if bindingScopes[n.Content(src)] == nil {
							bindingScopes[n.Content(src)] = map[scopeKey]bool{}
						}
						bindingScopes[n.Content(src)][key(scope)] = true
						// Global declarations can rebind the imported module name.
						for parent := n.Parent(); !parent.IsNull() && parent.StartByte() >= scope.StartByte(); parent = parent.Parent() {
							if parent.Type() == "global_statement" {
								bindingScopes[n.Content(src)][key(root)] = true
								break
							}
						}
						break
					}
				}
			}
		}
		for i := uint32(0); i < n.NamedChildCount(); i++ {
			checkUses(n.NamedChild(i))
		}
	}
	checkUses(root)
	var out map[string]map[int]map[int]bool
	for spelling, b := range bindings {
		if b.ambiguous {
			continue
		}
		for _, call := range b.calls {
			shadowed, insideFunction := false, false
			for scope := call.Parent(); !scope.IsNull(); scope = scope.Parent() {
				if !isScope(scope) {
					continue
				}
				// Defaults, annotations, and class bases run in the enclosing scope.
				if scope.Type() == "function_definition" || scope.Type() == "lambda" || scope.Type() == "class_definition" {
					if !contains(scope.ChildByFieldName("body"), call) {
						continue
					}
				}
				if scope.Type() == "list_comprehension" || scope.Type() == "set_comprehension" || scope.Type() == "dictionary_comprehension" || scope.Type() == "generator_expression" {
					// Only the leftmost iterable is evaluated outside the implicit scope.
					outerIterable := false
					for i := uint32(0); i < scope.NamedChildCount(); i++ {
						clause := scope.NamedChild(i)
						if clause.Type() == "for_in_clause" {
							outerIterable = contains(clause.ChildByFieldName("right"), call)
							break
						}
					}
					if outerIterable {
						continue
					}
				}
				// A class namespace is not a closure for methods or nested functions.
				if !(scope.Type() == "class_definition" && insideFunction) && bindingScopes[spelling][key(scope)] {
					shadowed = true
					break
				}
				if scope.Type() == "function_definition" || scope.Type() == "lambda" {
					insideFunction = true
				}
			}
			if shadowed {
				continue
			}
			point := call.StartPoint()
			line, column := int(point.Row), int(point.Column)+1
			if out == nil {
				out = map[string]map[int]map[int]bool{}
			}
			if out[spelling] == nil {
				out[spelling] = map[int]map[int]bool{}
			}
			if out[spelling][line] == nil {
				out[spelling][line] = map[int]bool{}
			}
			out[spelling][line][column] = true
		}
	}
	return out
}

func pythonModuleMatches(caller, module, target string) bool {
	dots := len(module) - len(strings.TrimLeft(module, "."))
	name := strings.TrimLeft(module, ".")
	if strings.Contains(name, "..") {
		return false
	}
	base := ""
	if dots > 0 {
		base = path.Dir(caller)
		for i := 1; i < dots; i++ {
			base = path.Dir(base)
			if base == "." || base == "/" {
				return false
			}
		}
	}
	mod := path.Clean(path.Join(base, strings.ReplaceAll(name, ".", "/")))
	target = path.Clean(target)
	return target == mod+".py" || target == path.Join(mod, "__init__.py")
}

// pythonMayBindIdentifier conservatively recognizes binding sites while allowing
// harmless reads of an imported value. Dynamic rebinding is not resolved.
func pythonMayBindIdentifier(id sitter.Node) bool {
	contains := func(container, node sitter.Node) bool {
		return !container.IsNull() && container.StartByte() <= node.StartByte() && node.EndByte() <= container.EndByte()
	}
	for n := id.Parent(); !n.IsNull(); n = n.Parent() {
		switch n.Type() {
		case "attribute", "subscript":
			return false
		case "assignment", "augmented_assignment", "named_expression":
			if contains(n.ChildByFieldName("left"), id) || contains(n.ChildByFieldName("name"), id) {
				return true
			}
		case "for_statement", "for_in_clause":
			if contains(n.ChildByFieldName("left"), id) {
				return true
			}
		case "function_definition", "class_definition":
			if contains(n.ChildByFieldName("name"), id) {
				return true
			}
		case "parameters", "lambda_parameters", "import_statement", "import_from_statement", "delete_statement", "global_statement", "nonlocal_statement", "as_pattern", "case_pattern", "keyword_pattern":
			return true
		}
	}
	return false
}
