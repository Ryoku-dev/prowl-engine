package extract

import sitter "github.com/alexaandru/go-tree-sitter-bare"

func init() {
	register(tsExtractor{lang: "typescript"})
	register(tsExtractor{lang: "tsx"})
}

// tsExtractor handles both TypeScript (.ts) and TSX (.tsx). The two grammars
// share node names, so one query and one extractor serve both; only the grammar
// id differs (tsx additionally parses JSX).
type tsExtractor struct{ lang string }

func (e tsExtractor) Lang() string { return e.lang }

// tsSCM captures named declarations worth finding by name (functions, classes,
// interfaces, type aliases, enums, methods), module-level const/var (so an
// arrow-function component like `export const App = () => ...` is found), and
// import sources as include edges. Class/interface/type names are
// type_identifier in TypeScript, unlike JavaScript's identifier.
const tsSCM = `
(function_declaration name: (identifier) @func.name) @func.def
(function_signature name: (identifier) @func.name) @func.def
(generator_function_declaration name: (identifier) @func.name) @func.def
(class_declaration name: (type_identifier) @class.name) @class.def
(abstract_class_declaration name: (type_identifier) @class.name) @class.def
(interface_declaration name: (type_identifier) @iface.name) @iface.def
(type_alias_declaration name: (type_identifier) @type.name) @type.def
(enum_declaration name: (identifier) @enum.name) @enum.def
(enum_declaration name: (identifier) @member.owner body: (enum_body (property_identifier) @member.name))
(enum_declaration name: (identifier) @member.owner body: (enum_body (enum_assignment name: (property_identifier) @member.name) @member.def))
(enum_declaration name: (identifier) @member.owner body: (enum_body (string) @member.string))
(enum_declaration name: (identifier) @member.owner body: (enum_body (enum_assignment name: (string) @member.string) @member.def))
(internal_module name: [(identifier) (nested_identifier)] @module.name) @module.def
(method_definition name: [(property_identifier) (private_property_identifier)] @method.name) @method.def
(method_signature name: (property_identifier) @method.name) @method.def
(public_field_definition name: [(property_identifier) (private_property_identifier)] @property.name) @property.def
(property_signature name: (property_identifier) @property.name) @property.def
(import_statement source: (string (string_fragment) @import.src))
(export_statement source: (string (string_fragment) @import.src))
(call_expression function: (identifier) @req.fn arguments: (arguments . (string (string_fragment) @req.src)))
(call_expression function: (import) arguments: (arguments . (string (string_fragment) @import.src)))
(program (lexical_declaration (variable_declarator name: [(object_pattern) (array_pattern)] @var.pattern) @var.def))
(program (variable_declaration (variable_declarator name: [(object_pattern) (array_pattern)] @var.pattern) @var.def))
(program (export_statement declaration: (lexical_declaration (variable_declarator name: [(object_pattern) (array_pattern)] @var.pattern) @var.def)))
(program (export_statement declaration: (variable_declaration (variable_declarator name: [(object_pattern) (array_pattern)] @var.pattern) @var.def)))
(program (lexical_declaration (variable_declarator name: (identifier) @var.name) @var.def))
(program (variable_declaration (variable_declarator name: (identifier) @var.name) @var.def))
(program (export_statement declaration: (lexical_declaration (variable_declarator name: (identifier) @var.name) @var.def)))
(program (export_statement declaration: (variable_declaration (variable_declarator name: (identifier) @var.name) @var.def)))
(ambient_declaration (lexical_declaration (variable_declarator name: (identifier) @var.name) @var.def))
(ambient_declaration (variable_declaration (variable_declarator name: (identifier) @var.name) @var.def))
(internal_module body: (statement_block (lexical_declaration (variable_declarator name: (identifier) @var.name) @var.def)))
(internal_module body: (statement_block (variable_declaration (variable_declarator name: (identifier) @var.name) @var.def)))
(internal_module body: (statement_block (export_statement declaration: (lexical_declaration (variable_declarator name: (identifier) @var.name) @var.def))))
(internal_module body: (statement_block (export_statement declaration: (variable_declaration (variable_declarator name: (identifier) @var.name) @var.def))))
(internal_module body: (statement_block (lexical_declaration (variable_declarator name: [(object_pattern) (array_pattern)] @var.pattern) @var.def)))
(internal_module body: (statement_block (variable_declaration (variable_declarator name: [(object_pattern) (array_pattern)] @var.pattern) @var.def)))
(internal_module body: (statement_block (export_statement declaration: (lexical_declaration (variable_declarator name: [(object_pattern) (array_pattern)] @var.pattern) @var.def))))
(internal_module body: (statement_block (export_statement declaration: (variable_declaration (variable_declarator name: [(object_pattern) (array_pattern)] @var.pattern) @var.def))))
`

func (e tsExtractor) Extract(src []byte) (Result, error) {
	var r Result
	scopes := make(map[jsScopeKey]bool)
	err := queryEach(e.lang, src, []byte(tsSCM), func(caps []capture) {
		if n, ok := capNode(caps, "member.string"); ok {
			if name, valid := jsStringLiteral(n.Content(src)); valid {
				end := line(n)
				if d, ok := capNode(caps, "member.def"); ok {
					end = endLine(d)
				}
				symbol := Symbol{Name: name, Kind: "enum_member", StartLine: line(n), EndLine: end, NameOffset: int(n.StartByte()) + 1}
				if owner, ok := capNode(caps, "member.owner"); ok {
					symbol.Parent = owner.Content(src)
					symbol.ParentOffset = int(owner.StartByte()) + 1
				}
				r.Symbols = append(r.Symbols, symbol)
			}
		}
		if n, ok := capNode(caps, "member.name"); ok {
			end := line(n)
			if d, ok := capNode(caps, "member.def"); ok {
				end = endLine(d)
			}
			symbol := Symbol{Name: n.Content(src), Kind: "enum_member", StartLine: line(n), EndLine: end, NameOffset: int(n.StartByte()) + 1}
			if owner, ok := capNode(caps, "member.owner"); ok {
				symbol.Parent = owner.Content(src)
				symbol.ParentOffset = int(owner.StartByte()) + 1
			}
			r.Symbols = append(r.Symbols, symbol)
		}
		for _, named := range []struct{ name, def, kind string }{
			{"func.name", "func.def", "function"}, {"class.name", "class.def", "class"},
			{"iface.name", "iface.def", "interface"}, {"type.name", "type.def", "type"},
			{"enum.name", "enum.def", "enum"}, {"module.name", "module.def", "module"},
		} {
			before := len(r.Symbols)
			addNamed(&r, caps, src, named.name, named.def, named.kind, e.lang)
			if len(r.Symbols) > before {
				if n, ok := capNode(caps, named.name); ok {
					tsSetOwner(&r.Symbols[len(r.Symbols)-1], n.Parent(), src, true)
				}
			}
		}
		before := len(r.Symbols)
		addNamed(&r, caps, src, "method.name", "method.def", "method", e.lang)
		addNamed(&r, caps, src, "property.name", "property.def", "property", e.lang)
		if len(r.Symbols) > before {
			for _, name := range []string{"method.name", "property.name"} {
				if n, ok := capNode(caps, name); ok {
					tsSetOwner(&r.Symbols[len(r.Symbols)-1], n, src, false)
				}
			}
		}
		if n, ok := capNode(caps, "import.src"); ok {
			r.Edges = append(r.Edges, RawEdge{Kind: "includes", Raw: n.Content(src), Line: line(n)})
		}
		if fn, ok := capNode(caps, "req.fn"); ok && fn.Content(src) == "require" && !jsRequireShadowed(fn, src, scopes) {
			if n, ok := capNode(caps, "req.src"); ok {
				r.Edges = append(r.Edges, RawEdge{Kind: "includes", Raw: n.Content(src), Line: line(n)})
			}
		}
		if n, ok := capNode(caps, "var.pattern"); ok {
			if d, ok := capNode(caps, "var.def"); ok {
				before := len(r.Symbols)
				appendValuePattern(&r, n, d, src)
				for i := before; i < len(r.Symbols); i++ {
					tsSetOwner(&r.Symbols[i], n, src, true)
				}
			}
		}
		if n, ok := capNode(caps, "var.name"); ok {
			kind, sig := "variable", ""
			end, cx := line(n), 0
			if d, ok := capNode(caps, "var.def"); ok {
				v := d.ChildByFieldName("value")
				if !v.IsNull() {
					end = endLine(v)
					if jsIsFunc(v.Type()) {
						kind, cx, sig = "function", complexity(v, e.lang), signatureOf(v, src)
					}
				}
			}
			r.Symbols = append(r.Symbols, Symbol{Name: n.Content(src), Kind: kind, Signature: sig, StartLine: line(n), EndLine: end, NameOffset: int(n.StartByte()) + 1, Complexity: cx})
			tsSetOwner(&r.Symbols[len(r.Symbols)-1], n, src, true)
		}
	})
	r.Chunks = chunkStructured(src, r.Symbols, 40)
	return r, err
}

func tsSetOwner(sym *Symbol, node sitter.Node, src []byte, namespaceOnly bool) {
	for parent := node.Parent(); !parent.IsNull(); parent = parent.Parent() {
		switch parent.Type() {
		case "object":
			return
		case "method_definition", "method_signature":
			if parent.StartByte() != node.Parent().StartByte() {
				return
			}
			continue
		case "function_declaration", "function_expression", "arrow_function", "generator_function_declaration":
			return
		case "class_declaration", "abstract_class_declaration", "interface_declaration":
			if namespaceOnly {
				return
			}
		case "internal_module":
			if !namespaceOnly {
				return
			}
		default:
			continue
		}
		name := parent.ChildByFieldName("name")
		if !name.IsNull() && (name.Type() == "identifier" || name.Type() == "type_identifier" || name.Type() == "nested_identifier") {
			sym.Parent = name.Content(src)
			sym.ParentOffset = int(name.StartByte()) + 1
		}
		return
	}
}
