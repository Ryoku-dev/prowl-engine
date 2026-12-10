package query

import (
	sitter "github.com/alexaandru/go-tree-sitter-bare"
	"github.com/neur0map/prowl/internal/parse"
)

// rustFilterConditionalCalls drops calls whose enclosing cfg is false or unknown.
func rustFilterConditionalCalls(source string, positions map[int][]int, features []string, known bool, cfg map[string]bool) (map[int][]int, bool, bool) {
	src := []byte(source)
	tree, err := parse.Parse("rust", src)
	if err != nil {
		return nil, false, false
	}
	defer tree.Close()
	root := tree.RootNode()
	if root.HasError() {
		return nil, false, false
	}
	enabled := map[string]bool{}
	for _, f := range features {
		enabled[f] = true
	}
	// 1 = active, 0 = inactive, -1 = unknown.
	attrState := func(attr string) int {
		if expanded, is, determined := rustExpandCfgAttr(attr, enabled, known, cfg); is {
			if !determined {
				return -1
			}
			if expanded == "" {
				return 1
			}
			attr = expanded
		}
		if is, active, determined := rustCfgFeatureValue(attr, enabled, known, cfg); is {
			if !determined {
				return -1
			}
			if !active {
				return 0
			}
			return 1
		}
		if rustConditionalAttribute.MatchString(attr) {
			return -1
		}
		return 1
	}
	combine := func(a, b int) int {
		if a == 0 || b == 0 {
			return 0
		}
		if a < 0 || b < 0 {
			return -1
		}
		return 1
	}
	excluded := map[int]map[int]bool{}
	limited := false
	mark := func(n sitter.Node, state int) {
		start, end := n.StartPoint(), n.EndPoint()
		for row, cols := range positions {
			for _, col := range cols {
				r, c := uint(row), uint(col-1)
				if r < start.Row || r > end.Row || (r == start.Row && c < start.Column) || (r == end.Row && c >= end.Column) {
					continue
				}
				if excluded[row] == nil {
					excluded[row] = map[int]bool{}
				}
				excluded[row][col] = true
				if state < 0 {
					limited = true
				}
			}
		}
	}
	var walk func(sitter.Node, int)
	walk = func(n sitter.Node, state int) {
		for i := uint32(0); i < n.NamedChildCount(); i++ {
			child := n.NamedChild(i)
			if child.Type() == "inner_attribute_item" {
				state = combine(state, attrState(child.Content(src)))
			}
		}
		if state != 1 {
			mark(n, state)
			return
		}
		pending := 1
		for i := uint32(0); i < n.NamedChildCount(); i++ {
			child := n.NamedChild(i)
			switch child.Type() {
			case "attribute_item":
				pending = combine(pending, attrState(child.Content(src)))
				continue
			case "inner_attribute_item", "line_comment", "block_comment":
				continue
			}
			walk(child, combine(state, pending))
			pending = 1
		}
	}
	walk(root, 1)
	result := map[int][]int{}
	for row, cols := range positions {
		for _, col := range cols {
			if !excluded[row][col] {
				result[row] = append(result[row], col)
			}
		}
	}
	return result, limited, true
}
