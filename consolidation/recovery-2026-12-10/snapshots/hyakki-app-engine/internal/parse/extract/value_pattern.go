package extract

import sitter "github.com/alexaandru/go-tree-sitter-bare"

func appendValuePattern(r *Result, node, definition sitter.Node, src []byte) {
	switch node.Type() {
	case "identifier", "shorthand_property_identifier_pattern":
		r.Symbols = append(r.Symbols, Symbol{Name: node.Content(src), Kind: "variable", Signature: signatureOf(definition, src), StartLine: line(node), EndLine: endLine(definition), NameOffset: int(node.StartByte()) + 1})
	case "pair_pattern":
		value := node.ChildByFieldName("value")
		if !value.IsNull() {
			appendValuePattern(r, value, definition, src)
		}
	case "assignment_pattern", "object_assignment_pattern":
		left := node.ChildByFieldName("left")
		if !left.IsNull() {
			appendValuePattern(r, left, definition, src)
		}
	case "pattern_list", "tuple_pattern", "list_pattern", "list_splat_pattern", "object_pattern", "array_pattern", "rest_pattern":
		for i := uint32(0); i < node.NamedChildCount(); i++ {
			appendValuePattern(r, node.NamedChild(i), definition, src)
		}
	}
}
