package query

import sitter "github.com/alexaandru/go-tree-sitter-bare"

func elixirCallPositions(root sitter.Node, src []byte, name string, directOnly bool) map[int][]int {
	positions := make(map[int][]int)
	var walk func(sitter.Node, bool)
	walk = func(n sitter.Node, signature bool) {
		if signature && n.Type() == "binary_operator" {
			left := n.ChildByFieldName("left")
			for i := uint32(0); i < n.NamedChildCount(); i++ {
				child := n.NamedChild(i)
				walk(child, !left.IsNull() && child.StartByte() == left.StartByte())
			}
			return
		}
		if n.Type() == "call" {
			target := n.ChildByFieldName("target")
			if !signature {
				direct := target.Type() == "identifier"
				if target.Type() == "dot" {
					target = target.ChildByFieldName("right")
				}
				if (!directOnly || direct) && !target.IsNull() && target.Type() == "identifier" && target.Content(src) == name {
					p := target.StartPoint()
					positions[int(p.Row)] = append(positions[int(p.Row)], int(p.Column)+1)
				}
			}
			targetName := n.ChildByFieldName("target").Content(src)
			def := targetName == "def" || targetName == "defp" || targetName == "defmacro" || targetName == "defmacrop"
			for i := uint32(0); i < n.NamedChildCount(); i++ {
				child := n.NamedChild(i)
				if def && child.Type() == "arguments" {
					for j := uint32(0); j < child.NamedChildCount(); j++ {
						walk(child.NamedChild(j), j == 0)
					}
				} else {
					walk(child, false)
				}
			}
			return
		}
		for i := uint32(0); i < n.NamedChildCount(); i++ {
			walk(n.NamedChild(i), signature)
		}
	}
	walk(root, false)
	return positions
}
