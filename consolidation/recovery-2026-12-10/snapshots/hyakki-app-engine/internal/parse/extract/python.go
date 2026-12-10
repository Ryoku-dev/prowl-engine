package extract

import (
	"strings"

	sitter "github.com/alexaandru/go-tree-sitter-bare"
)

func init() { register(pythonExtractor{}) }

type pythonExtractor struct{}

func (pythonExtractor) Lang() string { return "python" }

const pythonSCM = `
(assignment) @value.def
(named_expression name: (identifier) @named.name) @named.def
(for_statement left: (_) @loop.pattern) @loop.def
(with_item value: (as_pattern alias: (as_pattern_target (_) @with.pattern))) @with.def
(function_definition name: (identifier) @func.name) @func.def
(class_definition name: (identifier) @class.name) @class.def
(import_statement name: (dotted_name) @import.mod)
(import_statement name: (aliased_import name: (dotted_name) @import.mod))
(import_from_statement module_name: (dotted_name) @import.mod)
(import_from_statement module_name: (relative_import) @import.rel)
(import_from_statement) @import.from
`

func (pythonExtractor) Extract(src []byte) (Result, error) {
	var r Result
	err := queryEach("python", src, []byte(pythonSCM), func(caps []capture) {
		if n, ok := capNode(caps, "func.name"); ok {
			end, cx, sig, doc := line(n), 1, "", ""
			if d, ok := capNode(caps, "func.def"); ok {
				end, cx, sig, doc = endLine(d), complexity(d, "python"), signatureOf(d, src), pythonDocstring(d, src)
			}
			symbol := Symbol{Name: n.Content(src), Kind: "function", Signature: sig, StartLine: line(n), EndLine: end, Complexity: cx, Doc: doc}
			setPythonDefinitionOwner(&symbol, n, src)
			r.Symbols = append(r.Symbols, symbol)
		}
		if n, ok := capNode(caps, "class.name"); ok {
			end, sig, doc := line(n), "", ""
			if d, ok := capNode(caps, "class.def"); ok {
				end, sig, doc = endLine(d), signatureOf(d, src), pythonDocstring(d, src)
			}
			symbol := Symbol{Name: n.Content(src), Kind: "class", Signature: sig, StartLine: line(n), EndLine: end, NameOffset: int(n.StartByte()) + 1, Doc: doc}
			setPythonDefinitionOwner(&symbol, n, src)
			r.Symbols = append(r.Symbols, symbol)
		}
		if d, ok := capNode(caps, "value.def"); ok {
			if n := d.ChildByFieldName("left"); !n.IsNull() {
				appendPythonValue(&r, n, d, src)
			}
		}
		if d, ok := capNode(caps, "named.def"); ok {
			if n, ok := capNode(caps, "named.name"); ok {
				appendPythonNamedValue(&r, n, d, src)
			}
		}
		if _, ok := capNode(caps, "loop.def"); ok {
			if n, ok := capNode(caps, "loop.pattern"); ok {
				appendPythonValue(&r, n, n, src)
			}
		}
		if _, ok := capNode(caps, "with.def"); ok {
			if n, ok := capNode(caps, "with.pattern"); ok {
				appendPythonValue(&r, n, n, src)
			}
		}
		if n, ok := capNode(caps, "import.mod"); ok {
			r.Edges = append(r.Edges, RawEdge{Kind: "includes", Raw: n.Content(src), Line: line(n)})
		}
		if n, ok := capNode(caps, "import.rel"); ok {
			r.Edges = append(r.Edges, RawEdge{Kind: "includes", Raw: n.Content(src), Line: line(n)})
		}
		if n, ok := capNode(caps, "import.from"); ok {
			module := n.ChildByFieldName("module_name")
			if !module.IsNull() {
				prefix := module.Content(src)
				if !strings.HasSuffix(prefix, ".") {
					prefix += "."
				}
				for i := uint32(0); i < n.NamedChildCount(); i++ {
					child := n.NamedChild(i)
					if child.StartByte() == module.StartByte() {
						continue
					}
					if child.Type() == "aliased_import" {
						child = child.ChildByFieldName("name")
					}
					if child.Type() == "dotted_name" {
						r.Edges = append(r.Edges, RawEdge{Kind: "includes", Raw: prefix + child.Content(src), Line: line(child)})
					}
				}
			}
		}
	})
	r.Chunks = chunkStructured(src, r.Symbols, 40)
	return r, err
}

func setPythonDefinitionOwner(symbol *Symbol, name sitter.Node, src []byte) {
	definition := name.Parent()
	for parent := definition.Parent(); !parent.IsNull(); parent = parent.Parent() {
		switch parent.Type() {
		case "function_definition", "lambda":
			return
		case "class_definition":
			owner := parent.ChildByFieldName("name")
			if !owner.IsNull() {
				symbol.Parent = owner.Content(src)
				symbol.ParentOffset = int(owner.StartByte()) + 1
			}
			return
		}
	}
}

// pythonDocstring returns the docstring that opens a function or class body: the
// first statement of the body when it is a string literal, stripped to its inner
// text. Python's contract lives in this docstring, which sits inside the body
// rather than in a leading comment, so the generic upward comment walk cannot
// see it; capturing it here lets that high-signal prose be scored on its own.
func pythonDocstring(def sitter.Node, src []byte) string {
	body, ok := firstChildOfType(def, "block")
	if !ok || body.NamedChildCount() == 0 {
		return ""
	}
	first := body.NamedChild(0)
	if first.Type() != "expression_statement" {
		return ""
	}
	str, ok := firstChildOfType(first, "string")
	if !ok {
		return ""
	}
	if content, ok := firstChildOfType(str, "string_content"); ok {
		return content.Content(src)
	}
	return str.Content(src)
}

func appendPythonValue(r *Result, node, definition sitter.Node, src []byte) {
	appendPythonScopedValue(r, node, definition, src, false)
}

func appendPythonNamedValue(r *Result, node, definition sitter.Node, src []byte) {
	appendPythonScopedValue(r, node, definition, src, true)
}

func appendPythonScopedValue(r *Result, node, definition sitter.Node, src []byte, named bool) {
	for parent := node.Parent(); !parent.IsNull(); parent = parent.Parent() {
		switch parent.Type() {
		case "function_definition", "lambda":
			return
		case "list_comprehension", "set_comprehension", "dictionary_comprehension", "generator_expression":
			if !named {
				return
			}
		case "class_definition":
			name := parent.ChildByFieldName("name")
			if name.IsNull() {
				return
			}
			start := len(r.Symbols)
			appendValuePattern(r, node, definition, src)
			for i := start; i < len(r.Symbols); i++ {
				r.Symbols[i].Parent = name.Content(src)
				r.Symbols[i].ParentOffset = int(name.StartByte()) + 1
			}
			return
		case "module":
			appendValuePattern(r, node, definition, src)
			return
		}
	}
}
