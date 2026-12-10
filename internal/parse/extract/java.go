package extract

func init() { register(javaExtractor{}) }

type javaExtractor struct{}

func (javaExtractor) Lang() string { return "java" }

const javaSCM = `
(class_declaration name: (identifier) @class.name) @class.def
(record_declaration name: (identifier) @class.name) @class.def
(interface_declaration name: (identifier) @iface.name) @iface.def
(enum_declaration name: (identifier) @enum.name) @enum.def
(enum_constant name: (identifier) @member.name) @member.def
(method_declaration name: (identifier) @method.name) @method.def
(constructor_declaration name: (identifier) @method.name) @method.def
(compact_constructor_declaration name: (identifier) @method.name) @method.def
(field_declaration (variable_declarator name: (identifier) @variable.name)) @variable.def
(record_declaration parameters: (formal_parameters (formal_parameter name: (identifier) @variable.name) @variable.def))
(record_declaration parameters: (formal_parameters (spread_parameter (variable_declarator name: (identifier) @variable.name)) @variable.def))
(import_declaration (scoped_identifier) @import.path)
`

func (javaExtractor) Extract(src []byte) (Result, error) {
	var r Result
	err := queryEach("java", src, []byte(javaSCM), func(caps []capture) {
		addOwnedVariable(&r, caps, src, "java")
		for _, named := range []struct{ name, def, kind string }{
			{"class.name", "class.def", "class"}, {"iface.name", "iface.def", "interface"},
			{"enum.name", "enum.def", "enum"}, {"method.name", "method.def", "method"},
			{"member.name", "member.def", "enum_member"},
		} {
			before := len(r.Symbols)
			addNamed(&r, caps, src, named.name, named.def, named.kind, "java")
			if len(r.Symbols) > before {
				if n, ok := capNode(caps, named.name); ok {
					for parent := n.Parent().Parent(); !parent.IsNull(); parent = parent.Parent() {
						switch parent.Type() {
						case "object_creation_expression", "lambda_expression", "block", "static_initializer", "method_declaration", "constructor_declaration", "compact_constructor_declaration":
							goto methodOwnerDone
						case "class_declaration", "record_declaration", "interface_declaration", "enum_declaration":
							owner := parent.ChildByFieldName("name")
							if !owner.IsNull() {
								r.Symbols[len(r.Symbols)-1].Parent = owner.Content(src)
								r.Symbols[len(r.Symbols)-1].ParentOffset = int(owner.StartByte()) + 1
							}
							goto methodOwnerDone
						}
					}
				}
			methodOwnerDone:
			}
		}
		if n, ok := capNode(caps, "import.path"); ok {
			r.Edges = append(r.Edges, RawEdge{Kind: "includes", Raw: n.Content(src), Line: line(n)})
		}
	})
	r.Chunks = chunkStructured(src, r.Symbols, 40)
	return r, err
}
