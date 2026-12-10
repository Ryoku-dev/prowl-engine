package query

import sitter "github.com/alexaandru/go-tree-sitter-bare"

func dartCallPositions(root sitter.Node, src []byte, name string, directOnly bool) map[int][]int {
	positions := make(map[int][]int)
	var walk func(sitter.Node)
	walk = func(n sitter.Node) {
		if !directOnly && n.Type() == "cascade_section" && n.NamedChildCount() >= 2 {
			selector, arguments := n.NamedChild(0), n.NamedChild(1)
			if selector.Type() == "cascade_selector" && selector.NamedChildCount() > 0 && arguments.Type() == "argument_part" {
				target := selector.NamedChild(selector.NamedChildCount() - 1)
				if target.Type() == "identifier" && target.Content(src) == name {
					p := target.StartPoint()
					positions[int(p.Row)] = append(positions[int(p.Row)], int(p.Column)+1)
				}
			}
		}
		var target sitter.Node
		qualified := false
		for i := uint32(0); i < n.NamedChildCount(); i++ {
			child := n.NamedChild(i)
			if child.Type() == "identifier" {
				target = child
				qualified = false
			} else if child.Type() == "selector" && child.NamedChildCount() > 0 {
				part := child.NamedChild(0)
				switch part.Type() {
				case "unconditional_assignable_selector", "conditional_assignable_selector":
					target = sitter.Node{}
					if part.NamedChildCount() > 0 {
						target = part.NamedChild(part.NamedChildCount() - 1)
					}
					qualified = true
				case "argument_part":
					if !target.IsNull() && (!directOnly || !qualified) && target.Type() == "identifier" && target.Content(src) == name {
						p := target.StartPoint()
						positions[int(p.Row)] = append(positions[int(p.Row)], int(p.Column)+1)
					}
					target = sitter.Node{}
				default:
					target = sitter.Node{}
				}
			} else {
				target = sitter.Node{}
			}
			walk(child)
		}
	}
	walk(root)
	return positions
}
