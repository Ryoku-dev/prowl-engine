package query

import (
	"path"
	"strings"

	sitter "github.com/alexaandru/go-tree-sitter-bare"
	"github.com/neur0map/prowl/internal/parse"
)

// jsImportAliases finds local names of directly imported symbols. It deliberately
// does not resolve package aliases, re-exports, or runtime bindings.
func jsImportAliases(file, text, symbolFile, symbolName string) []string {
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
	root := tree.RootNode()
	var aliases []string
	hasTypeModifier := func(n sitter.Node) bool {
		for i := uint32(0); i < n.ChildCount(); i++ {
			if n.Child(i).Type() == "type" {
				return true
			}
		}
		return false
	}
	var walk func(sitter.Node)
	walk = func(n sitter.Node) {
		if n.Type() == "import_statement" && !n.HasError() && !hasTypeModifier(n) {
			source := n.ChildByFieldName("source")
			raw := source.Content(src)
			if len(raw) >= 2 && (raw[0] == '\'' || raw[0] == '"') && raw[len(raw)-1] == raw[0] {
				module := raw[1 : len(raw)-1]
				if jsModuleMatches(file, module, symbolFile) {
					var find func(sitter.Node)
					find = func(child sitter.Node) {
						if child.Type() == "import_specifier" && !hasTypeModifier(child) {
							original := child.ChildByFieldName("name")
							alias := child.ChildByFieldName("alias")
							if !original.IsNull() && !alias.IsNull() && original.Content(src) == symbolName {
								aliases = append(aliases, alias.Content(src))
							}
						}
						for i := uint32(0); i < child.NamedChildCount(); i++ {
							find(child.NamedChild(i))
						}
					}
					find(n)
				}
			}
		}
		for i := uint32(0); i < n.NamedChildCount(); i++ {
			walk(n.NamedChild(i))
		}
	}
	walk(root)
	return aliases
}

func jsModuleMatches(file, module, symbolFile string) bool {
	if !strings.HasPrefix(module, "./") && !strings.HasPrefix(module, "../") {
		return false
	}
	target := path.Clean(path.Join(path.Dir(file), module))
	symbolFile = path.Clean(symbolFile)
	if target == symbolFile {
		return true
	}
	ext := path.Ext(target)
	if ext == ".mjs" && strings.TrimSuffix(target, ext)+".mts" == symbolFile {
		return true
	}
	if ext == ".cjs" && strings.TrimSuffix(target, ext)+".cts" == symbolFile {
		return true
	}
	// TS commonly imports emitted .js paths that correspond to .ts/.tsx sources.
	if ext == ".js" || ext == ".mjs" || ext == ".cjs" {
		target = strings.TrimSuffix(target, ext)
	}
	for _, suffix := range []string{".ts", ".tsx", ".mts", ".cts", ".js", ".jsx", ".mjs", ".cjs", "/index.ts", "/index.tsx", "/index.mts", "/index.cts", "/index.js", "/index.jsx", "/index.mjs", "/index.cjs"} {
		if target+suffix == symbolFile {
			return true
		}
	}
	return false
}

// jsShadowedParameterCallPositions identifies calls bound to local parameters or
// declarations. Lines and byte columns are one-based.
func jsShadowedParameterCallPositions(file, source, name string) map[int]map[int]bool {
	lang := parse.Detect(file, []byte(source))
	if lang != "javascript" && lang != "typescript" && lang != "tsx" {
		return nil
	}
	src := []byte(source)
	tree, err := parse.Parse(lang, src)
	if err != nil {
		return nil
	}
	defer tree.Close()
	if tree.RootNode().HasError() {
		return nil
	}
	parameterHasName := func(params sitter.Node) bool {
		var contains func(sitter.Node) bool
		contains = func(n sitter.Node) bool {
			switch n.Type() {
			case "identifier", "shorthand_property_identifier_pattern":
				return n.Content(src) == name
			case "type_annotation", "type_identifier", "computed_property_name":
				return false
			case "assignment_pattern", "object_assignment_pattern":
				left := n.ChildByFieldName("left")
				return !left.IsNull() && contains(left)
			case "required_parameter", "optional_parameter":
				pattern := n.ChildByFieldName("pattern")
				if !pattern.IsNull() {
					return contains(pattern)
				}
			}
			for i := uint32(0); i < n.NamedChildCount(); i++ {
				if contains(n.NamedChild(i)) {
					return true
				}
			}
			return false
		}
		return !params.IsNull() && contains(params)
	}
	// Lexical declarations shadow throughout their block, including the temporal
	// dead zone. Do not inspect nested blocks here: they have their own scope.
	var blockBinds func(sitter.Node) bool
	blockBinds = func(block sitter.Node) bool {
		for i := uint32(0); i < block.NamedChildCount(); i++ {
			child := block.NamedChild(i)
			switch child.Type() {
			case "switch_case", "switch_default":
				if blockBinds(child) {
					return true
				}
			case "lexical_declaration":
				for j := uint32(0); j < child.NamedChildCount(); j++ {
					decl := child.NamedChild(j)
					if decl.Type() == "variable_declarator" && parameterHasName(decl.ChildByFieldName("name")) {
						return true
					}
				}
			case "function_declaration", "generator_function_declaration", "class_declaration":
				id := child.ChildByFieldName("name")
				if !id.IsNull() && id.Content(src) == name {
					return true
				}
			}
		}
		return false
	}
	// var declarations are function-scoped even when nested in blocks.
	var functionBindsVar func(sitter.Node) bool
	functionBindsVar = func(n sitter.Node) bool {
		switch n.Type() {
		case "function_declaration", "function_expression", "generator_function_declaration", "generator_function", "arrow_function", "method_definition", "class_static_block":
			return false
		case "for_in_statement":
			for i := uint32(0); i < n.ChildCount(); i++ {
				if n.Child(i).Type() == "var" && parameterHasName(n.ChildByFieldName("left")) {
					return true
				}
			}
		case "variable_declaration":
			for i := uint32(0); i < n.NamedChildCount(); i++ {
				decl := n.NamedChild(i)
				if decl.Type() == "variable_declarator" && parameterHasName(decl.ChildByFieldName("name")) {
					return true
				}
			}
		}
		for i := uint32(0); i < n.NamedChildCount(); i++ {
			if functionBindsVar(n.NamedChild(i)) {
				return true
			}
		}
		return false
	}
	lines := map[int]map[int]bool{}
	var walk func(sitter.Node, bool)
	walk = func(n sitter.Node, shadowed bool) {
		switch n.Type() {
		case "class_static_block":
			shadowed = shadowed || functionBindsVar(n.ChildByFieldName("body"))
		case "function_declaration", "function_expression", "generator_function_declaration", "generator_function", "arrow_function", "method_definition":
			shadowed = shadowed || parameterHasName(n.ChildByFieldName("parameters")) || parameterHasName(n.ChildByFieldName("parameter")) || functionBindsVar(n.ChildByFieldName("body"))
			if n.Type() == "function_expression" || n.Type() == "generator_function" {
				id := n.ChildByFieldName("name")
				shadowed = shadowed || (!id.IsNull() && id.Content(src) == name)
			}
		case "catch_clause":
			shadowed = shadowed || parameterHasName(n.ChildByFieldName("parameter"))
		case "for_in_statement":
			for i := uint32(0); i < n.ChildCount(); i++ {
				if n.Child(i).Type() == "let" || n.Child(i).Type() == "const" {
					shadowed = shadowed || parameterHasName(n.ChildByFieldName("left"))
				}
			}
		case "for_statement":
			initializer := n.ChildByFieldName("initializer")
			if initializer.Type() == "lexical_declaration" {
				for i := uint32(0); i < initializer.NamedChildCount(); i++ {
					decl := initializer.NamedChild(i)
					if decl.Type() == "variable_declarator" && parameterHasName(decl.ChildByFieldName("name")) {
						shadowed = true
					}
				}
			}
		case "statement_block", "switch_body":
			shadowed = shadowed || blockBinds(n)
		}
		if shadowed && n.Type() == "call_expression" {
			fn := n.ChildByFieldName("function")
			for fn.Type() == "parenthesized_expression" && fn.NamedChildCount() == 1 {
				fn = fn.NamedChild(0)
			}
			if fn.Type() == "identifier" && fn.Content(src) == name {
				point := fn.StartPoint()
				line, column := int(point.Row)+1, int(point.Column)+1
				if lines[line] == nil {
					lines[line] = map[int]bool{}
				}
				lines[line][column] = true
			}
		}
		for i := uint32(0); i < n.NamedChildCount(); i++ {
			walk(n.NamedChild(i), shadowed)
		}
	}
	walk(tree.RootNode(), false)
	return lines
}
