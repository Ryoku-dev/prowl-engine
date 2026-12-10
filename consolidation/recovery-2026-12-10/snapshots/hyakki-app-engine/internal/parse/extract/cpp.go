package extract

import (
	"math/big"
	"regexp"
	"sort"
	"strings"

	sitter "github.com/alexaandru/go-tree-sitter-bare"
	"github.com/neur0map/prowl/internal/cppcommands"
)

func init() { register(cppExtractor{}) }

type cppExtractor struct{}

var cppIntegerLiteral = regexp.MustCompile(`(?i)^(0x[0-9a-f](?:'?[0-9a-f])*|0b[01](?:'?[01])*|0(?:'?[0-7])*|[1-9](?:'?[0-9])*)(?:u(?:ll|l|z)?|(?:ll|l|z)u?)?$`)

func (cppExtractor) Lang() string { return "cpp" }

const cppSCM = `
(preproc_include path: (_) @include.target)
(preproc_def name: (identifier) @macro.name) @macro.def
(preproc_function_def name: (identifier) @macro.name) @macro.def
(preproc_call directive: (preproc_directive) @directive argument: (preproc_arg) @directive.arg)
(class_specifier name: (type_identifier) @class.name body: (field_declaration_list)) @class.def
(struct_specifier name: (type_identifier) @struct.name body: (field_declaration_list)) @struct.def
(enum_specifier name: (type_identifier) @enum.name body: (enumerator_list)) @enum.def
(alias_declaration name: (type_identifier) @alias.name) @alias.def
(type_definition declarator: (_) @typedef.declarator) @typedef.def
(declaration declarator: (identifier) @variable.name) @variable.def
(declaration declarator: (init_declarator declarator: (pointer_declarator declarator: (identifier) @variable.name))) @variable.def
(declaration declarator: (array_declarator declarator: (identifier) @variable.name)) @variable.def
(declaration declarator: (init_declarator declarator: (array_declarator declarator: (identifier) @variable.name))) @variable.def
(field_declaration declarator: (pointer_declarator declarator: (field_identifier) @variable.name)) @variable.def
(field_declaration declarator: (array_declarator declarator: (field_identifier) @variable.name)) @variable.def
(declaration declarator: (pointer_declarator declarator: (identifier) @variable.name)) @variable.def
(field_declaration declarator: (field_identifier) @variable.name) @variable.def
(declaration declarator: (init_declarator declarator: (identifier) @variable.name)) @variable.def
(field_declaration declarator: (function_declarator declarator: (field_identifier) @method.name)) @method.def
(function_definition declarator: (function_declarator declarator: (field_identifier) @method.name)) @method.def
(function_definition declarator: (function_declarator declarator: (identifier) @func.name)) @func.def
(function_definition declarator: (function_declarator declarator: (qualified_identifier) @func.name)) @func.def
`

func (cppExtractor) Extract(src []byte) (Result, error) {
	var r Result
	macroHeaders := make(map[string]string)
	compilerMacrosSafe := true
	compilerMacrosUnmodified := true
	touchedMacros := make(map[string]bool)
	var previousIncludes []cppcommands.PriorInclude
	err := queryEach("cpp", src, []byte(cppSCM), func(caps []capture) {
		if len(caps) == 0 || cppConditionState(caps[0].Node, src) == -1 {
			return
		}
		if p, ok := capNode(caps, "include.target"); ok {
			var previous *cppcommands.PriorInclude
			switch p.Type() {
			case "string_literal":
				for i := uint32(0); i < p.NamedChildCount(); i++ {
					if content := p.NamedChild(i); content.Type() == "string_content" {
						r.Edges = append(r.Edges, RawEdge{Kind: "includes", Raw: content.Content(src), Line: line(content)})
						previous = &cppcommands.PriorInclude{Path: content.Content(src)}
					}
				}
			case "system_lib_string":
				value := p.Content(src)
				if len(value) > 2 && value[0] == '<' && value[len(value)-1] == '>' {
					r.Edges = append(r.Edges, RawEdge{Kind: "includes_system", Raw: value[1 : len(value)-1], Line: line(p)})
					previous = &cppcommands.PriorInclude{Path: value[1 : len(value)-1], System: true}
				}
			case "identifier":
				if path, system, found := cppMacroHeader(macroHeaders, p.Content(src)); found {
					kind := "includes"
					if system {
						kind = "includes_system"
					}
					r.Edges = append(r.Edges, RawEdge{Kind: kind, Raw: path, Line: line(p)})
				} else if compilerMacrosSafe && !touchedMacros[p.Content(src)] && cppConditionState(p, src) == 1 && !cppMacroStateMayChange(src[:p.StartByte()]) {
					kind := "includes_compiler_macro"
					raw := p.Content(src)
					if !compilerMacrosUnmodified || len(previousIncludes) > 0 {
						kind = "includes_compiler_macro_direct"
						names := make([]string, 0, len(touchedMacros))
						for name := range touchedMacros {
							if name != "" {
								names = append(names, name)
							}
						}
						sort.Strings(names)
						raw += "|" + strings.Join(names, ",")
						if len(previousIncludes) > 0 {
							raw += "|" + cppcommands.EncodePriorIncludes(previousIncludes)
						}
					}
					r.Edges = append(r.Edges, RawEdge{Kind: kind, Raw: raw, Line: line(p)})
				}
			}
			if previous == nil {
				compilerMacrosSafe = false
			} else {
				previousIncludes = append(previousIncludes, *previous)
			}
			clear(macroHeaders)
		}
		if n, ok := capNode(caps, "macro.name"); ok {
			compilerMacrosUnmodified = false
			def, _ := capNode(caps, "macro.def")
			name := n.Content(src)
			touchedMacros[name] = true
			delete(macroHeaders, name)
			if valueNode := def.ChildByFieldName("value"); def.Type() == "preproc_def" && !valueNode.IsNull() && cppConditionState(def, src) == 1 {
				value := cppMacroReplacement(valueNode.Content(src))
				if len(value) > 2 && value[0] == '"' && value[len(value)-1] == '"' && !strings.ContainsAny(value[1:len(value)-1], "\\\"\n\r") {
					macroHeaders[name] = value
				} else if len(value) > 2 && value[0] == '<' && value[len(value)-1] == '>' && !strings.ContainsAny(value[1:len(value)-1], "<>\n\r") {
					macroHeaders[name] = value
				} else if cppMacroIdentifier(value) {
					macroHeaders[name] = value
				}
			}
		}
		if directive, ok := capNode(caps, "directive"); ok {
			switch directive.Content(src) {
			case "#undef":
				compilerMacrosUnmodified = false
				arg, _ := capNode(caps, "directive.arg")
				name := strings.TrimSpace(arg.Content(src))
				end := strings.IndexFunc(name, func(r rune) bool {
					return !(r == '_' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9')
				})
				if end >= 0 {
					name = name[:end]
				}
				delete(macroHeaders, name)
				touchedMacros[name] = true
			case "#include_next", "#import":
				compilerMacrosSafe = false
				clear(macroHeaders)
			case "#pragma":
				arg, _ := capNode(caps, "directive.arg")
				if strings.HasPrefix(strings.TrimSpace(arg.Content(src)), "pop_macro") {
					compilerMacrosSafe = false
					clear(macroHeaders)
				}
			}
		}
		addCppNamed(&r, caps, src, "class.name", "class.def", "class")
		addCppNamed(&r, caps, src, "struct.name", "struct.def", "struct")
		addCppNamed(&r, caps, src, "enum.name", "enum.def", "enum")
		addCppNamed(&r, caps, src, "alias.name", "alias.def", "type")
		if declarator, ok := capNode(caps, "typedef.declarator"); ok {
			if name := cppTypedefName(declarator); !name.IsNull() {
				addCppNamed(&r, append(caps, capture{Name: "typedef.name", Node: name}), src, "typedef.name", "typedef.def", "type")
			}
		}
		addCppNamed(&r, caps, src, "macro.name", "macro.def", "macro")
		if n, ok := capNode(caps, "variable.name"); ok && !cppInsideFunction(n) {
			addCppNamed(&r, caps, src, "variable.name", "variable.def", "variable")
		}
		addCppNamed(&r, caps, src, "method.name", "method.def", "method")
		if n, ok := capNode(caps, "func.name"); ok {
			end, cx, sig := line(n), 1, ""
			if d, ok := capNode(caps, "func.def"); ok {
				end, cx, sig = endLine(d), complexity(d, "cpp"), signatureOf(d, src)
			}
			r.Symbols = append(r.Symbols, Symbol{Name: n.Content(src), Kind: "function", Signature: sig, StartLine: line(n), EndLine: end, Complexity: cx})
		}
	})
	r.Chunks = chunkStructured(src, r.Symbols, 40)
	return r, err
}

func cppTypedefName(node sitter.Node) sitter.Node {
	for !node.IsNull() {
		if node.Type() == "type_identifier" {
			return node
		}
		switch node.Type() {
		case "pointer_declarator", "array_declarator", "function_declarator":
			node = node.ChildByFieldName("declarator")
		case "parenthesized_declarator", "reference_declarator":
			var next sitter.Node
			for i := uint32(0); i < node.NamedChildCount(); i++ {
				child := node.NamedChild(i)
				switch child.Type() {
				case "type_identifier", "pointer_declarator", "reference_declarator", "array_declarator", "function_declarator", "parenthesized_declarator":
					if !next.IsNull() {
						return sitter.Node{}
					}
					next = child
				}
			}
			if next.IsNull() {
				return sitter.Node{}
			}
			node = next
		default:
			return sitter.Node{}
		}
	}
	return node
}

// Pragma operators can be introduced outside preprocessor directives, including
// through token pasting. In that case the preceding macro state is unknown.
func cppMacroStateMayChange(prefix []byte) bool {
	text := strings.ReplaceAll(string(prefix), "??/", "\\")
	text = strings.ReplaceAll(text, "\\\r\n", "")
	text = strings.ReplaceAll(text, "\\\n", "")
	return strings.Contains(text, "_Pragma") || strings.Contains(text, "__pragma") || strings.Contains(text, "##") || strings.Contains(text, "%:%:")
}

// Comments are replaced by whitespace before macro replacement in C and C++.
func cppMacroReplacement(value string) string {
	value = strings.ReplaceAll(value, "\\\r\n", "")
	value = strings.ReplaceAll(value, "\\\n", "")
	var result strings.Builder
	for i := 0; i < len(value); {
		if value[i] == '"' || value[i] == '\'' {
			quote := value[i]
			result.WriteByte(value[i])
			i++
			for i < len(value) {
				c := value[i]
				result.WriteByte(c)
				i++
				if c == '\\' && i < len(value) {
					result.WriteByte(value[i])
					i++
				} else if c == quote {
					break
				}
			}
			continue
		}
		if i+1 < len(value) && value[i:i+2] == "//" {
			break
		}
		if i+1 < len(value) && value[i:i+2] == "/*" {
			end := strings.Index(value[i+2:], "*/")
			if end < 0 {
				return ""
			}
			result.WriteByte(' ')
			i += end + 4
			continue
		}
		result.WriteByte(value[i])
		i++
	}
	return strings.TrimSpace(result.String())
}

func cppMacroIdentifier(value string) bool {
	if value == "" {
		return false
	}
	for i, c := range value {
		if c != '_' && !(c >= 'a' && c <= 'z') && !(c >= 'A' && c <= 'Z') && !(i > 0 && c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}

func cppMacroHeader(macros map[string]string, name string) (string, bool, bool) {
	seen := make(map[string]bool)
	for !seen[name] {
		seen[name] = true
		value, ok := macros[name]
		if !ok {
			return "", false, false
		}
		if strings.HasPrefix(value, "<") {
			return value[1 : len(value)-1], true, true
		}
		if strings.HasPrefix(value, "\"") {
			return value[1 : len(value)-1], false, true
		}
		name = value
	}
	return "", false, false
}

// Return -1 for definitely inactive, 0 for unknown, and 1 for definitely active.
// Unknown build-defined macros remain unknown; boolean short-circuiting can still
// prove a branch active or inactive without knowing their values.
func cppConditionState(n sitter.Node, src []byte) int {
	state := 1
	for child, p := n, n.Parent(); !p.IsNull(); child, p = p, p.Parent() {
		switch p.Type() {
		case "preproc_if", "preproc_ifdef", "preproc_elif", "preproc_elifdef":
			condition := p.ChildByFieldName("condition")
			value := cppConditionValue(condition, src)
			alt := p.ChildByFieldName("alternative")
			if !alt.IsNull() && alt.StartByte() == child.StartByte() && alt.EndByte() == child.EndByte() {
				value = -value
			}
			if value == -1 {
				return -1
			}
			if value == 0 {
				state = 0
			}
		}
	}
	return state
}

func cppConditionValue(n sitter.Node, src []byte) int {
	if n.IsNull() {
		return 0
	}
	if value, ok := cppComparableInteger(n, src); ok {
		if value.Sign() == 0 {
			return -1
		}
		return 1
	}
	switch n.Type() {
	case "number_literal":
		literal := n.Content(src)
		if strings.HasPrefix(literal, "-") || strings.HasPrefix(literal, "+") {
			literal = literal[1:]
		}
		if match := cppIntegerLiteral.FindStringSubmatch(literal); match != nil {
			value, ok := new(big.Int).SetString(strings.ReplaceAll(match[1], "'", ""), 0)
			if ok {
				if value.Sign() == 0 {
					return -1
				}
				return 1
			}
		}
	case "parenthesized_expression":
		if n.NamedChildCount() == 1 {
			return cppConditionValue(n.NamedChild(0), src)
		}
	case "unary_expression":
		switch n.ChildByFieldName("operator").Content(src) {
		case "!":
			return -cppConditionValue(n.ChildByFieldName("argument"), src)
		case "+", "-":
			return cppConditionValue(n.ChildByFieldName("argument"), src)
		}
	case "binary_expression":
		operator := n.ChildByFieldName("operator").Content(src)
		if left, ok := cppComparableInteger(n.ChildByFieldName("left"), src); ok && (operator == "==" || operator == "!=" || operator == "<" || operator == "<=" || operator == ">" || operator == ">=") {
			if right, ok := cppComparableInteger(n.ChildByFieldName("right"), src); ok {
				comparison := left.Cmp(right)
				var result bool
				switch operator {
				case "==":
					result = comparison == 0
				case "!=":
					result = comparison != 0
				case "<":
					result = comparison < 0
				case "<=":
					result = comparison <= 0
				case ">":
					result = comparison > 0
				case ">=":
					result = comparison >= 0
				}
				if result {
					return 1
				}
				return -1
			}
		}
		left := cppConditionValue(n.ChildByFieldName("left"), src)
		right := cppConditionValue(n.ChildByFieldName("right"), src)
		switch operator {
		case "&&":
			if left == -1 || right == -1 {
				return -1
			}
			if left == 1 && right == 1 {
				return 1
			}
		case "||":
			if left == 1 || right == 1 {
				return 1
			}
			if left == -1 && right == -1 {
				return -1
			}
		}
	}
	return 0
}

// Limit comparisons to nonnegative signed-range values: wider literals can have
// implementation-dependent signedness and unknown build configuration.
func cppComparableInteger(n sitter.Node, src []byte) (*big.Int, bool) {
	for n.Type() == "parenthesized_expression" && n.NamedChildCount() == 1 {
		n = n.NamedChild(0)
	}
	if n.Type() == "number_literal" {
		match := cppIntegerLiteral.FindStringSubmatch(n.Content(src))
		if match == nil {
			return nil, false
		}
		value, ok := new(big.Int).SetString(strings.ReplaceAll(match[1], "'", ""), 0)
		return value, ok && value.BitLen() <= 63
	}
	if n.Type() != "binary_expression" {
		return nil, false
	}
	left, ok := cppComparableInteger(n.ChildByFieldName("left"), src)
	if !ok {
		return nil, false
	}
	right, ok := cppComparableInteger(n.ChildByFieldName("right"), src)
	if !ok {
		return nil, false
	}
	value := new(big.Int)
	switch n.ChildByFieldName("operator").Content(src) {
	case "+":
		value.Add(left, right)
	case "-":
		value.Sub(left, right)
	case "*":
		value.Mul(left, right)
	case "/":
		if right.Sign() == 0 {
			return nil, false
		}
		value.Quo(left, right)
	case "%":
		if right.Sign() == 0 {
			return nil, false
		}
		value.Rem(left, right)
	case "&":
		value.And(left, right)
	case "|":
		value.Or(left, right)
	case "^":
		value.Xor(left, right)
	case "<<", ">>":
		if !right.IsUint64() || right.Uint64() >= 63 {
			return nil, false
		}
		if n.ChildByFieldName("operator").Content(src) == "<<" {
			value.Lsh(left, uint(right.Uint64()))
		} else {
			value.Rsh(left, uint(right.Uint64()))
		}
	default:
		return nil, false
	}
	return value, value.Sign() >= 0 && value.BitLen() <= 63
}

func addCppNamed(r *Result, caps []capture, src []byte, nameCap, defCap, kind string) {
	def, ok := capNode(caps, defCap)
	if !ok {
		return
	}
	before := len(r.Symbols)
	addNamed(r, caps, src, nameCap, defCap, kind, "cpp")
	if len(r.Symbols) > before {
		name, offset := cppParentType(def, src)
		r.Symbols[len(r.Symbols)-1].Parent = name
		r.Symbols[len(r.Symbols)-1].ParentOffset = offset
	}
}

func cppInsideFunction(n sitter.Node) bool {
	for p := n.Parent(); !p.IsNull(); p = p.Parent() {
		if p.Type() == "function_definition" || p.Type() == "lambda_expression" {
			return true
		}
	}
	return false
}

func cppParentType(n sitter.Node, src []byte) (string, int) {
	for p := n.Parent(); !p.IsNull(); p = p.Parent() {
		if p.Type() == "function_definition" || p.Type() == "lambda_expression" {
			return "", 0
		}
		if p.Type() == "class_specifier" || p.Type() == "struct_specifier" {
			name := p.ChildByFieldName("name")
			if !name.IsNull() {
				return name.Content(src), int(name.StartByte()) + 1
			}
		}
	}
	return "", 0
}
