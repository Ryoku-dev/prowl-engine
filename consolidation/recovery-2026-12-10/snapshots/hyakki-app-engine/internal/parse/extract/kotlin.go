package extract

import (
	"strings"

	sitter "github.com/alexaandru/go-tree-sitter-bare"
	"github.com/neur0map/prowl/internal/parse"
)

func init() { register(kotlinExtractor{}) }

type kotlinExtractor struct{}

func (kotlinExtractor) Lang() string { return "kotlin" }

// kotlinSCM captures classes (and interfaces, which share the class_declaration
// node), objects, functions, and import edges. The grammar marks an enum with an
// enum_class_body and a wildcard import with a wildcard_import child, both
// inspected in Go. Imports are FQCNs (`com.foo.Bar`) resolved by the JVM pass.
const kotlinSCM = `
(class_declaration (type_identifier) @class.name) @class.def
(object_declaration (type_identifier) @object.name) @object.def
(function_declaration (simple_identifier) @func.name) @func.def
(property_declaration (variable_declaration (simple_identifier) @variable.name)) @variable.def
(class_parameter (binding_pattern_kind) (simple_identifier) @variable.name) @variable.def
(import_header (identifier) @import.path) @import.hdr
`

func (kotlinExtractor) Extract(src []byte) (Result, error) {
	var r Result
	parsed, offsets := kotlinRecover(src)
	err := queryEach("kotlin", parsed, []byte(kotlinSCM), func(caps []capture) {
		if n, ok := capNode(caps, "variable.name"); ok && !variableInsideCallable(n) {
			addOwnedVariable(&r, caps, parsed, "kotlin")
		}
		if n, ok := capNode(caps, "class.name"); ok {
			kind, end := "class", line(n)
			if d, ok := capNode(caps, "class.def"); ok {
				end = endLine(d)
				if hasChildType(d, "enum_class_body") {
					kind = "enum"
				}
			}
			r.Symbols = append(r.Symbols, Symbol{Name: n.Content(parsed), Kind: kind, StartLine: line(n), EndLine: end, NameOffset: int(n.StartByte()) + 1})
		}
		if n, ok := capNode(caps, "object.name"); ok {
			end := line(n)
			if d, ok := capNode(caps, "object.def"); ok {
				end = endLine(d)
			}
			r.Symbols = append(r.Symbols, Symbol{Name: n.Content(parsed), Kind: "object", StartLine: line(n), EndLine: end, NameOffset: int(n.StartByte()) + 1})
		}
		before := len(r.Symbols)
		addNamed(&r, caps, parsed, "func.name", "func.def", "function", "kotlin")
		if len(r.Symbols) > before {
			if n, ok := capNode(caps, "func.name"); ok {
				for parent := n.Parent().Parent(); !parent.IsNull(); parent = parent.Parent() {
					switch parent.Type() {
					case "function_declaration", "lambda_literal", "anonymous_function":
						goto functionOwnerDone
					case "class_declaration", "object_declaration":
						if owner, ok := firstChildOfType(parent, "type_identifier"); ok {
							r.Symbols[len(r.Symbols)-1].Parent = owner.Content(parsed)
							r.Symbols[len(r.Symbols)-1].ParentOffset = int(owner.StartByte()) + 1
						}
						goto functionOwnerDone
					}
				}
			}
		functionOwnerDone:
		}
		if n, ok := capNode(caps, "import.path"); ok {
			raw := n.Content(parsed)
			if h, ok := capNode(caps, "import.hdr"); ok && hasChildType(h, "wildcard_import") {
				raw += ".*" // `import com.foo.*` -> matches the Java wildcard form
			}
			r.Edges = append(r.Edges, RawEdge{Kind: "includes", Raw: raw, Line: line(n)})
		}
	})
	if offsets != nil {
		for i := range r.Symbols {
			s := &r.Symbols[i]
			if s.NameOffset > 0 {
				s.NameOffset = offsets[s.NameOffset-1] + 1
			}
			if s.ParentOffset > 0 {
				s.ParentOffset = offsets[s.ParentOffset-1] + 1
			}
		}
	}
	r.Chunks = chunkStructured(src, r.Symbols, 40)
	return r, err
}

// The upstream grammar sometimes requires an explicit terminator before a
// same-line closing brace. Accept a partial retry only when it reduces errors
// without introducing any outside the original malformed regions.
func kotlinRecover(src []byte) ([]byte, []int) {
	tree, err := parse.Parse("kotlin", src)
	if err != nil {
		return src, nil
	}
	defer tree.Close()
	if !tree.RootNode().HasError() {
		return src, nil
	}
	braces := make(map[int]bool)
	var collect func(sitter.Node)
	collect = func(n sitter.Node) {
		typ := n.Type()
		if strings.Contains(typ, "string") || strings.Contains(typ, "comment") || typ == "character_literal" {
			return
		}
		if typ == "}" && !n.IsMissing() {
			braces[int(n.StartByte())] = true
			return
		}
		for i := uint32(0); i < n.ChildCount(); i++ {
			collect(n.Child(i))
		}
	}
	collect(tree.RootNode())
	parsed := make([]byte, 0, len(src)+len(braces))
	offsets := make([]int, 1, len(src)+len(braces)+1)
	for i, c := range src {
		if braces[i] {
			j := i - 1
			for j >= 0 && (src[j] == ' ' || src[j] == '\t' || src[j] == '\r' || src[j] == '\n') {
				j--
			}
			if j >= 0 && src[j] != '{' && src[j] != ';' {
				parsed = append(parsed, ';')
				offsets = append(offsets, i)
			}
		}
		parsed = append(parsed, c)
		offsets = append(offsets, i+1)
	}
	if len(parsed) == len(src) {
		return src, nil
	}
	retry, err := parse.Parse("kotlin", parsed)
	if err != nil {
		return src, nil
	}
	defer retry.Close()
	if !kotlinErrorsImproved(tree.RootNode(), retry.RootNode(), offsets) {
		return src, nil
	}
	return parsed, offsets
}

type kotlinErrorRange struct{ start, end int }

func kotlinErrorRanges(root sitter.Node, offsets []int) []kotlinErrorRange {
	var ranges []kotlinErrorRange
	var visit func(sitter.Node)
	visit = func(n sitter.Node) {
		if n.IsError() || n.IsMissing() {
			start, end := int(n.StartByte()), int(n.EndByte())
			if offsets != nil {
				start, end = offsets[start], offsets[end]
			}
			if end <= start {
				end = start + 1
			}
			ranges = append(ranges, kotlinErrorRange{start, end})
			return
		}
		for i := uint32(0); i < n.ChildCount(); i++ {
			visit(n.Child(i))
		}
	}
	visit(root)
	return ranges
}

func kotlinErrorsImproved(original, retry sitter.Node, offsets []int) bool {
	before := kotlinErrorRanges(original, nil)
	after := kotlinErrorRanges(retry, offsets)
	beforeSize, afterSize := 0, 0
	for _, r := range before {
		beforeSize += r.end - r.start
	}
	i := 0
	for _, r := range after {
		afterSize += r.end - r.start
		for i < len(before) && before[i].end <= r.start {
			i++
		}
		if i == len(before) || r.start < before[i].start || r.end > before[i].end {
			return false
		}
	}
	return afterSize < beforeSize
}

// hasChildType reports whether n has a named child of the given type.
func hasChildType(n sitter.Node, typ string) bool {
	for i := uint32(0); i < n.NamedChildCount(); i++ {
		if n.NamedChild(i).Type() == typ {
			return true
		}
	}
	return false
}
