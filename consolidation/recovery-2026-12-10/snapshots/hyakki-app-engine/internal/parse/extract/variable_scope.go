package extract

import sitter "github.com/alexaandru/go-tree-sitter-bare"

func variableInsideCallable(n sitter.Node) bool {
	for parent := n.Parent(); !parent.IsNull(); parent = parent.Parent() {
		switch parent.Type() {
		case "function_declaration", "function_body", "anonymous_initializer", "secondary_constructor", "anonymous_function", "lambda_literal", "method", "singleton_method", "lambda":
			return true
		}
	}
	return false
}

func addOwnedVariable(r *Result, caps []capture, src []byte, lang string) {
	before := len(r.Symbols)
	addNamed(r, caps, src, "variable.name", "variable.def", "variable", lang)
	if len(r.Symbols) == before {
		return
	}
	n, ok := capNode(caps, "variable.name")
	if !ok {
		return
	}
	for parent := n.Parent(); !parent.IsNull(); parent = parent.Parent() {
		owner := false
		switch lang {
		case "java", "csharp", "php":
			switch parent.Type() {
			case "class_declaration", "interface_declaration", "enum_declaration", "struct_declaration", "record_declaration", "trait_declaration":
				owner = true
			}
		case "kotlin":
			owner = parent.Type() == "class_declaration" || parent.Type() == "object_declaration"
		case "ruby":
			owner = parent.Type() == "class" || parent.Type() == "module"
		}
		if !owner {
			continue
		}
		name := parent.ChildByFieldName("name")
		if name.IsNull() {
			for i := uint32(0); i < parent.NamedChildCount(); i++ {
				child := parent.NamedChild(i)
				if child.Type() == "type_identifier" || child.Type() == "constant" {
					name = child
					break
				}
			}
		}
		if !name.IsNull() {
			r.Symbols[len(r.Symbols)-1].Parent = name.Content(src)
			r.Symbols[len(r.Symbols)-1].ParentOffset = int(name.StartByte()) + 1
		}
		return
	}
}
