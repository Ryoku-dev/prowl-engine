package extract

import sitter "github.com/alexaandru/go-tree-sitter-bare"

type jsScopeKey struct {
	kind       string
	start, end uint
}

func jsRequireShadowed(call sitter.Node, src []byte, cache map[jsScopeKey]bool) bool {
	for parent := call.Parent(); !parent.IsNull(); parent = parent.Parent() {
		key := jsScopeKey{parent.Type(), parent.StartByte(), parent.EndByte()}
		body := parent.ChildByFieldName("body")
		inBody := !body.IsNull() && call.StartByte() >= body.StartByte() && call.EndByte() <= body.EndByte()
		if !inBody {
			key.kind += ":outer"
		}
		if shadowed, ok := cache[key]; ok {
			if shadowed {
				return true
			}
			continue
		}
		shadowed := false
		switch parent.Type() {
		case "program", "statement_block":
			shadowed = jsScopeBindsRequire(parent, src)
		case "switch_body":
			for i := uint32(0); i < parent.NamedChildCount() && !shadowed; i++ {
				arm := parent.NamedChild(i)
				if arm.Type() == "switch_case" || arm.Type() == "switch_default" {
					shadowed = jsScopeBindsRequire(arm, src)
				}
			}
		case "function_declaration", "function_expression", "generator_function_declaration", "generator_function", "arrow_function", "method_definition":
			parameters := parent.ChildByFieldName("parameters")
			if parameters.IsNull() {
				parameters = parent.ChildByFieldName("parameter")
			}
			shadowed = !parameters.IsNull() && jsPatternBindsRequire(parameters, src)
			if parent.Type() == "function_expression" || parent.Type() == "generator_function" {
				name := parent.ChildByFieldName("name")
				shadowed = shadowed || (!name.IsNull() && name.Content(src) == "require")
			}
			shadowed = shadowed || (inBody && jsHoistedVarBindsRequire(body, src))
		case "class":
			name := parent.ChildByFieldName("name")
			shadowed = inBody && !name.IsNull() && name.Content(src) == "require"
		case "catch_clause":
			param := parent.ChildByFieldName("parameter")
			shadowed = !param.IsNull() && jsPatternBindsRequire(param, src)
		case "for_statement":
			init := parent.ChildByFieldName("initializer")
			shadowed = !init.IsNull() && (init.Type() == "lexical_declaration" || init.Type() == "variable_declaration") && jsVariableDeclarationBindsRequire(init, src)
		case "for_in_statement":
			left := parent.ChildByFieldName("left")
			shadowed = !left.IsNull() && jsForHasBinding(parent) && jsPatternBindsRequire(left, src)
		default:
			continue
		}
		cache[key] = shadowed
		if shadowed {
			return true
		}
	}
	return false
}

func jsForHasBinding(n sitter.Node) bool {
	for i := uint32(0); i < n.ChildCount(); i++ {
		switch n.Child(i).Type() {
		case "let", "const", "var":
			return true
		}
	}
	return false
}

func jsScopeBindsRequire(scope sitter.Node, src []byte) bool {
	for i := uint32(0); i < scope.NamedChildCount(); i++ {
		n := scope.NamedChild(i)
		if n.Type() == "export_statement" {
			n = n.ChildByFieldName("declaration")
			if n.IsNull() {
				continue
			}
		}
		switch n.Type() {
		case "lexical_declaration", "variable_declaration":
			if jsVariableDeclarationBindsRequire(n, src) {
				return true
			}
		case "function_declaration", "generator_function_declaration", "class_declaration":
			name := n.ChildByFieldName("name")
			if !name.IsNull() && name.Content(src) == "require" {
				return true
			}
		case "import_statement":
			if jsImportBindsRequire(n, src) {
				return true
			}
		}
	}
	if scope.Type() == "program" && jsHoistedVarBindsRequire(scope, src) {
		return true
	}
	return false
}

func jsVariableDeclarationBindsRequire(n sitter.Node, src []byte) bool {
	for i := uint32(0); i < n.NamedChildCount(); i++ {
		child := n.NamedChild(i)
		if child.Type() == "variable_declarator" {
			name := child.ChildByFieldName("name")
			if !name.IsNull() && jsPatternBindsRequire(name, src) {
				return true
			}
		}
	}
	return false
}

func jsHoistedVarBindsRequire(n sitter.Node, src []byte) bool {
	switch n.Type() {
	case "function_declaration", "function_expression", "generator_function_declaration", "generator_function", "arrow_function", "method_definition", "class_declaration", "class":
		return false
	case "variable_declaration":
		return jsVariableDeclarationBindsRequire(n, src)
	case "for_in_statement":
		for i := uint32(0); i < n.ChildCount(); i++ {
			if n.Child(i).Type() == "var" {
				left := n.ChildByFieldName("left")
				if !left.IsNull() && jsPatternBindsRequire(left, src) {
					return true
				}
			}
		}
	}
	for i := uint32(0); i < n.NamedChildCount(); i++ {
		if jsHoistedVarBindsRequire(n.NamedChild(i), src) {
			return true
		}
	}
	return false
}

func jsImportBindsRequire(n sitter.Node, src []byte) bool {
	if jsHasTypeToken(n) {
		return false
	}
	var walk func(sitter.Node) bool
	walk = func(node sitter.Node) bool {
		switch node.Type() {
		case "import_specifier":
			if jsHasTypeToken(node) {
				return false
			}
			name := node.ChildByFieldName("alias")
			if name.IsNull() {
				name = node.ChildByFieldName("name")
			}
			return !name.IsNull() && name.Content(src) == "require"
		case "identifier":
			return node.Content(src) == "require"
		case "string":
			return false
		}
		for i := uint32(0); i < node.NamedChildCount(); i++ {
			if walk(node.NamedChild(i)) {
				return true
			}
		}
		return false
	}
	return walk(n)
}

func jsHasTypeToken(n sitter.Node) bool {
	for i := uint32(0); i < n.ChildCount(); i++ {
		if n.Child(i).Type() == "type" {
			return true
		}
	}
	return false
}

func jsPatternBindsRequire(n sitter.Node, src []byte) bool {
	switch n.Type() {
	case "identifier", "shorthand_property_identifier_pattern":
		return n.Content(src) == "require"
	case "required_parameter", "optional_parameter", "assignment_pattern", "object_assignment_pattern", "pair_pattern":
		for _, field := range []string{"pattern", "left", "value"} {
			child := n.ChildByFieldName(field)
			if !child.IsNull() {
				return jsPatternBindsRequire(child, src)
			}
		}
		return false
	case "formal_parameters", "object_pattern", "array_pattern", "rest_pattern":
		for i := uint32(0); i < n.NamedChildCount(); i++ {
			if jsPatternBindsRequire(n.NamedChild(i), src) {
				return true
			}
		}
	}
	return false
}
