package query

import (
	sitter "github.com/alexaandru/go-tree-sitter-bare"
	"github.com/neur0map/prowl/internal/parse"
	"strings"
)

// jsNamedReexports reports named runtime exports whose relative module path
// could refer to symbolFile. Path matches are candidates, not module resolution.
func jsNamedReexports(file, text, symbolFile, symbolName string) []string {
	return jsModuleBindings(file, text, symbolFile, symbolName, "export_statement", "export_specifier")
}

// jsImportBindings includes unaliased imports, needed when a barrel renames an export.
func jsImportBindings(file, text, symbolFile, symbolName string) []string {
	return jsModuleBindings(file, text, symbolFile, symbolName, "import_statement", "import_specifier")
}

func jsModuleBindings(file, text, symbolFile, symbolName, statementType, specifierType string) []string {
	lang := parse.Detect(file, []byte(text))
	if lang != "javascript" && lang != "typescript" && lang != "tsx" {
		return nil
	}
	src := []byte(text)
	tree, err := parse.Parse(lang, src)
	if err != nil {
		return nil
	}
	defer tree.Close()
	hasTypeModifier := func(n sitter.Node) bool {
		for i := uint32(0); i < n.ChildCount(); i++ {
			if n.Child(i).Type() == "type" {
				return true
			}
		}
		return false
	}
	var bindings []string
	var walk func(sitter.Node)
	walk = func(n sitter.Node) {
		if n.Type() == statementType && !n.HasError() && !hasTypeModifier(n) {
			source := n.ChildByFieldName("source")
			raw := ""
			if !source.IsNull() {
				raw = source.Content(src)
			}
			if len(raw) >= 2 && (raw[0] == '\'' || raw[0] == '"') && raw[len(raw)-1] == raw[0] && jsModuleMatches(file, raw[1:len(raw)-1], symbolFile) {
				if statementType == "export_statement" && symbolName != "default" {
					wildcard, namespace := false, false
					for i := uint32(0); i < n.ChildCount(); i++ {
						switch n.Child(i).Type() {
						case "*":
							wildcard = true
						case "namespace_export":
							namespace = true
						}
					}
					if wildcard && !namespace {
						bindings = append(bindings, symbolName)
					}
				}
				var find func(sitter.Node)
				find = func(child sitter.Node) {
					if child.Type() == specifierType && !hasTypeModifier(child) {
						name := child.ChildByFieldName("name")
						alias := child.ChildByFieldName("alias")
						if !name.IsNull() && name.Content(src) == symbolName {
							if !alias.IsNull() {
								bindings = append(bindings, alias.Content(src))
							} else {
								bindings = append(bindings, symbolName)
							}
						}
					}
					for i := uint32(0); i < child.NamedChildCount(); i++ {
						find(child.NamedChild(i))
					}
				}
				find(n)
			}
		}
		for i := uint32(0); i < n.NamedChildCount(); i++ {
			walk(n.NamedChild(i))
		}
	}
	walk(tree.RootNode())
	return bindings
}

// jsWildcardReexportModules extracts relative runtime wildcard exports once so
// callers can match many target modules without reparsing each barrel file.
func jsWildcardReexportModules(file, text string) []string {
	lang := parse.Detect(file, []byte(text))
	if lang != "javascript" && lang != "typescript" && lang != "tsx" {
		return nil
	}
	src := []byte(text)
	tree, err := parse.Parse(lang, src)
	if err != nil {
		return nil
	}
	defer tree.Close()
	var modules []string
	var walk func(sitter.Node)
	walk = func(n sitter.Node) {
		if n.Type() == "export_statement" && !n.HasError() {
			wildcard, namespace, typeOnly := false, false, false
			for i := uint32(0); i < n.ChildCount(); i++ {
				switch n.Child(i).Type() {
				case "*":
					wildcard = true
				case "namespace_export":
					namespace = true
				case "type":
					typeOnly = true
				}
			}
			source := n.ChildByFieldName("source")
			if wildcard && !namespace && !typeOnly && !source.IsNull() {
				raw := source.Content(src)
				if len(raw) >= 2 && (raw[0] == '\'' || raw[0] == '"') && raw[len(raw)-1] == raw[0] {
					module := raw[1 : len(raw)-1]
					if strings.HasPrefix(module, "./") || strings.HasPrefix(module, "../") {
						modules = append(modules, module)
					}
				}
			}
		}
		for i := uint32(0); i < n.NamedChildCount(); i++ {
			walk(n.NamedChild(i))
		}
	}
	walk(tree.RootNode())
	return modules
}
