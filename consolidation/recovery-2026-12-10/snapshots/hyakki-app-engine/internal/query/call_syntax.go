package query

import (
	"strings"

	sitter "github.com/alexaandru/go-tree-sitter-bare"
	"github.com/neur0map/prowl/internal/parse"
)

// syntaxCallLines finds syntactic calls, not resolved symbol identities. Incomplete
// chunks fall back to name matching so partial parsing cannot silently hide calls.
func syntaxCallLines(file, text, name string) (map[int]bool, bool) {
	return syntaxCallLinesMode(file, text, name, false)
}

func syntaxAliasCallLines(file, text, name string) (map[int]bool, bool) {
	return syntaxCallLinesMode(file, text, name, true)
}

func syntaxCallLinesMode(file, text, name string, directOnly bool) (map[int]bool, bool) {
	positions, ok := syntaxCallPositions(file, text, name, directOnly)
	if !ok {
		return nil, false
	}
	lines := make(map[int]bool, len(positions))
	for line := range positions {
		lines[line] = true
	}
	return lines, true
}

// Columns are one-based byte offsets, matching tree-sitter source positions.
func syntaxCallPositions(file, text, name string, directOnly bool) (map[int][]int, bool) {
	lang := parse.Detect(file, []byte(text))
	switch lang {
	case "go", "python", "javascript", "typescript", "tsx", "rust", "cpp", "java", "csharp", "php", "lua", "ruby", "kotlin", "swift", "dart", "elixir":
	default:
		return nil, false
	}
	// PHP chunks outside an opening tag parse as plain text without an error.
	// Ask the caller to retry with the complete indexed file instead.
	if lang == "php" && !strings.Contains(text, "<?") {
		return nil, false
	}
	src := []byte(text)
	tree, err := parse.Parse(lang, src)
	if err != nil {
		return nil, false
	}
	defer tree.Close()
	root := tree.RootNode()
	if root.HasError() {
		return nil, false
	}
	if lang == "dart" {
		return dartCallPositions(root, src, name, directOnly), true
	}
	if lang == "elixir" {
		return elixirCallPositions(root, src, name, directOnly), true
	}
	lines := make(map[int][]int)
	var walk func(sitter.Node)
	walk = func(n sitter.Node) {
		fn, call, direct := extraLanguageCallTarget(lang, n)
		if !call && (n.Type() == "call_expression" || (lang == "python" && n.Type() == "call")) {
			fn = n.ChildByFieldName("function")
			call = true
			direct = true
		}
		if call {
			fn = unwrapCallTarget(fn)
			if !directOnly {
				if fn.Type() == "conditional_access_expression" {
					for i := uint32(0); i < fn.NamedChildCount(); i++ {
						if child := fn.NamedChild(i); child.Type() == "member_binding_expression" {
							fn = child.ChildByFieldName("name")
							break
						}
					}
				}
				switch fn.Type() {
				case "selector_expression":
					fn = fn.ChildByFieldName("field")
				case "member_expression":
					fn = fn.ChildByFieldName("property")
				case "attribute":
					fn = fn.ChildByFieldName("attribute")
				case "field_expression":
					fn = fn.ChildByFieldName("field")
				case "scoped_identifier", "qualified_identifier", "member_access_expression":
					fn = fn.ChildByFieldName("name")
				case "dot_index_expression":
					fn = fn.ChildByFieldName("field")
				case "method_index_expression":
					fn = fn.ChildByFieldName("method")
				case "qualified_name":
					if fn.NamedChildCount() > 0 {
						fn = fn.NamedChild(fn.NamedChildCount() - 1)
					}
				}
				fn = unwrapCallTarget(fn)
			} else if !direct || (fn.Type() != "identifier" && fn.Type() != "simple_identifier" && !(lang == "php" && fn.Type() == "name") && !(lang == "ruby" && fn.Type() == "constant")) {
				fn = sitter.Node{}
			}
			if !fn.IsNull() && fn.Content(src) == name {
				point := fn.StartPoint()
				row := int(point.Row)
				lines[row] = append(lines[row], int(point.Column)+1)
			}
		}
		for i := uint32(0); i < n.NamedChildCount(); i++ {
			walk(n.NamedChild(i))
		}
	}
	walk(root)
	return lines, true
}
