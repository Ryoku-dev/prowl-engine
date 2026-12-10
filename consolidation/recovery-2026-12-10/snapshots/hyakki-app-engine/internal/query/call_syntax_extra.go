package query

import sitter "github.com/alexaandru/go-tree-sitter-bare"

func unwrapCallTarget(n sitter.Node) sitter.Node {
	for {
		switch n.Type() {
		case "parenthesized_expression":
			if n.NamedChildCount() != 1 {
				return n
			}
			n = n.NamedChild(0)
		case "generic_function":
			n = n.ChildByFieldName("function")
		case "template_function", "template_method":
			n = n.ChildByFieldName("name")
		case "generic_name":
			if n.NamedChildCount() == 0 {
				return n
			}
			n = n.NamedChild(0)
		default:
			return n
		}
	}
}

// extraLanguageCallTarget returns grammar-specific call targets, retaining
// whether a receiver or qualifier was present for direct-only lookups.
func extraLanguageCallTarget(lang string, n sitter.Node) (sitter.Node, bool, bool) {
	switch lang {
	case "ruby":
		if n.Type() == "call" {
			return n.ChildByFieldName("method"), true, n.ChildByFieldName("receiver").IsNull()
		}
	case "kotlin", "swift":
		if n.Type() == "call_expression" && n.NamedChildCount() > 0 {
			fn := n.NamedChild(0)
			if fn.Type() == "navigation_expression" {
				for i := uint32(0); i < fn.NamedChildCount(); i++ {
					part := fn.NamedChild(i)
					if part.Type() == "navigation_suffix" && part.NamedChildCount() > 0 {
						return part.NamedChild(part.NamedChildCount() - 1), true, false
					}
				}
			}
			return fn, true, true
		}
	case "java":
		if n.Type() == "method_invocation" {
			return n.ChildByFieldName("name"), true, n.ChildByFieldName("object").IsNull()
		}
	case "csharp":
		if n.Type() == "invocation_expression" {
			return n.ChildByFieldName("function"), true, true
		}
	case "php":
		switch n.Type() {
		case "function_call_expression":
			return n.ChildByFieldName("function"), true, true
		case "member_call_expression", "nullsafe_member_call_expression", "scoped_call_expression":
			return n.ChildByFieldName("name"), true, false
		}
	case "lua":
		if n.Type() == "function_call" {
			return n.ChildByFieldName("name"), true, true
		}
	}
	return sitter.Node{}, false, false
}
