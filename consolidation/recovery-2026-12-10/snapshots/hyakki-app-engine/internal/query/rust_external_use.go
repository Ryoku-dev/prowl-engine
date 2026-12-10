package query

import (
	"strings"

	sitter "github.com/alexaandru/go-tree-sitter-bare"
	"github.com/neur0map/prowl/internal/parse"
)

// rustExternalUseMatches verifies that a normalized binding originated from a
// bare external-crate use, rather than a same-named crate-local path.
func rustExternalUseMatches(source string, module []string, crate, export, imported string) bool {
	src := []byte(source)
	tree, err := parse.Parse("rust", src)
	if err != nil {
		return false
	}
	defer tree.Close()
	root := tree.RootNode()
	if root.HasError() {
		return false
	}
	scope := root
	for _, segment := range module {
		found := false
		for i := uint32(0); i < scope.NamedChildCount(); i++ {
			n := scope.NamedChild(i)
			id := n.ChildByFieldName("name")
			if n.Type() == "mod_item" && !id.IsNull() && id.Content(src) == segment {
				body := n.ChildByFieldName("body")
				if !body.IsNull() {
					scope = body
					found = true
					break
				}
			}
		}
		if !found {
			return false
		}
	}
	if len(module) > 0 {
		var bindsCrate func(sitter.Node) bool
		bindsCrate = func(n sitter.Node) bool {
			switch n.Type() {
			case "use_as_clause":
				a := n.ChildByFieldName("alias")
				return !a.IsNull() && a.Content(src) == crate
			case "scoped_use_list":
				return bindsCrate(n.ChildByFieldName("list"))
			case "use_list":
				for i := uint32(0); i < n.NamedChildCount(); i++ {
					if bindsCrate(n.NamedChild(i)) {
						return true
					}
				}
			case "identifier":
				return n.Content(src) == crate
			case "scoped_identifier":
				id := n.ChildByFieldName("name")
				return !id.IsNull() && id.Content(src) == crate
			}
			return false
		}
		for i := uint32(0); i < scope.NamedChildCount(); i++ {
			n := scope.NamedChild(i)
			if n.Type() == "mod_item" {
				id := n.ChildByFieldName("name")
				if !id.IsNull() && id.Content(src) == crate {
					return false
				}
			}
			if n.Type() == "use_declaration" {
				arg := n.ChildByFieldName("argument")
				if !arg.IsNull() && bindsCrate(arg) {
					return false
				}
				if !arg.IsNull() && strings.Contains(arg.Content(src), "*") && !strings.HasPrefix(arg.Content(src), crate+"::") {
					return false
				}
			}
		}
	}
	var visit func(sitter.Node, string) bool
	visit = func(n sitter.Node, prefix string) bool {
		switch n.Type() {
		case "scoped_use_list":
			p, l := n.ChildByFieldName("path"), n.ChildByFieldName("list")
			return !p.IsNull() && !l.IsNull() && visit(l, prefix+p.Content(src)+"::")
		case "use_list":
			for i := uint32(0); i < n.NamedChildCount(); i++ {
				if visit(n.NamedChild(i), prefix) {
					return true
				}
			}
		case "use_as_clause":
			p, a := n.ChildByFieldName("path"), n.ChildByFieldName("alias")
			return !p.IsNull() && !a.IsNull() && a.Content(src) == export && prefix+p.Content(src) == imported && strings.HasPrefix(imported, crate+"::")
		case "identifier", "scoped_identifier", "use_wildcard":
			p := prefix + n.Content(src)
			parts := strings.Split(p, "::")
			return len(parts) > 1 && parts[len(parts)-1] == export && p == imported && parts[0] == crate
		}
		return false
	}
	for i := uint32(0); i < scope.NamedChildCount(); i++ {
		n := scope.NamedChild(i)
		if n.Type() == "use_declaration" && visit(n.ChildByFieldName("argument"), "") {
			return true
		}
	}
	return false
}
