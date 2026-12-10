package extract

import (
	"go/ast"
	"go/parser"
	"go/token"
	"strconv"
)

func init() { register(goExtractor{}) }

type goExtractor struct{}

func (goExtractor) Lang() string { return "go" }

// goSCM captures the definitions worth searching by name (functions, methods,
// types) and import paths as include edges, mirroring the other language
// extractors. Call-graph edges are out of scope: Go symbol resolution is
// cross-file and package-aware, unlike the file-path includes prowl resolves.
const goSCM = `
(function_declaration name: (identifier) @func.name) @func.def
(method_declaration name: (field_identifier) @method.name) @method.def
(method_elem name: (field_identifier) @interface.method.name) @interface.method.def
(field_declaration name: (field_identifier) @field.name) @field.def
(field_declaration !name type: (_) @embedded.type) @embedded.def
(type_spec name: (type_identifier) @type.name) @type.def
(type_alias name: (type_identifier) @type.name) @type.def
(source_file (const_declaration (const_spec) @const.def))
(source_file (var_declaration (var_spec) @var.def))
(source_file (var_declaration (var_spec_list (var_spec) @var.def)))
(import_spec path: [(interpreted_string_literal) (raw_string_literal)] @import.path)
`

func (goExtractor) Extract(src []byte) (Result, error) {
	var r Result
	err := queryEach("go", src, []byte(goSCM), func(caps []capture) {
		if n, ok := capNode(caps, "func.name"); ok {
			end, cx, sig := line(n), 1, ""
			if d, ok := capNode(caps, "func.def"); ok {
				end, cx, sig = endLine(d), complexity(d, "go"), signatureOf(d, src)
			}
			r.Symbols = append(r.Symbols, Symbol{Name: n.Content(src), Kind: "function", Signature: sig, StartLine: line(n), EndLine: end, Complexity: cx})
		}
		if n, ok := capNode(caps, "method.name"); ok {
			end, cx, sig := line(n), 1, ""
			if d, ok := capNode(caps, "method.def"); ok {
				end, cx, sig = endLine(d), complexity(d, "go"), signatureOf(d, src)
			}
			r.Symbols = append(r.Symbols, Symbol{Name: n.Content(src), Kind: "method", Signature: sig, StartLine: line(n), EndLine: end, NameOffset: int(n.StartByte()) + 1, Complexity: cx})
		}
		if n, ok := capNode(caps, "interface.method.name"); ok {
			d, _ := capNode(caps, "interface.method.def")
			symbol := Symbol{Name: n.Content(src), Kind: "method", Signature: signatureOf(d, src), StartLine: line(n), EndLine: endLine(d), NameOffset: int(n.StartByte()) + 1}
			parent := d.Parent().Parent()
			if parent.Type() == "type_spec" || parent.Type() == "type_alias" {
				owner := parent.ChildByFieldName("name")
				if !owner.IsNull() {
					symbol.Parent = owner.Content(src)
					symbol.ParentOffset = int(owner.StartByte()) + 1
				}
			}
			r.Symbols = append(r.Symbols, symbol)
		}
		if n, ok := capNode(caps, "field.name"); ok {
			d, _ := capNode(caps, "field.def")
			symbol := Symbol{Name: n.Content(src), Kind: "field", Signature: signatureOf(d, src), StartLine: line(n), EndLine: endLine(d), NameOffset: int(n.StartByte()) + 1}
			parent := d.Parent().Parent().Parent()
			if parent.Type() == "type_spec" || parent.Type() == "type_alias" {
				owner := parent.ChildByFieldName("name")
				if !owner.IsNull() {
					symbol.Parent = owner.Content(src)
					symbol.ParentOffset = int(owner.StartByte()) + 1
				}
			}
			r.Symbols = append(r.Symbols, symbol)
		}
		if n, ok := capNode(caps, "embedded.type"); ok {
			d, _ := capNode(caps, "embedded.def")
			if n.Type() == "generic_type" {
				n = n.ChildByFieldName("type")
			}
			if n.Type() == "qualified_type" {
				n = n.ChildByFieldName("name")
			}
			if n.Type() == "type_identifier" {
				symbol := Symbol{Name: n.Content(src), Kind: "field", Signature: signatureOf(d, src), StartLine: line(n), EndLine: endLine(d), NameOffset: int(n.StartByte()) + 1}
				parent := d.Parent().Parent().Parent()
				if parent.Type() == "type_spec" || parent.Type() == "type_alias" {
					owner := parent.ChildByFieldName("name")
					if !owner.IsNull() {
						symbol.Parent = owner.Content(src)
						symbol.ParentOffset = int(owner.StartByte()) + 1
					}
				}
				r.Symbols = append(r.Symbols, symbol)
			}
		}
		if n, ok := capNode(caps, "type.name"); ok {
			end, sig := line(n), ""
			if d, ok := capNode(caps, "type.def"); ok {
				end, sig = endLine(d), signatureOf(d, src)
			}
			r.Symbols = append(r.Symbols, Symbol{Name: n.Content(src), Kind: "type", Signature: sig, StartLine: line(n), EndLine: end, NameOffset: int(n.StartByte()) + 1})
		}
		for _, value := range []struct{ def, kind string }{
			{"const.def", "constant"}, {"var.def", "variable"},
		} {
			if d, ok := capNode(caps, value.def); ok {
				for i := uint32(0); i < d.NamedChildCount(); i++ {
					n := d.NamedChild(i)
					if n.Type() != "identifier" {
						break
					}
					if n.Content(src) != "_" {
						r.Symbols = append(r.Symbols, Symbol{Name: n.Content(src), Kind: value.kind, Signature: signatureOf(d, src), StartLine: line(n), EndLine: endLine(d)})
					}
				}
			}
		}
		if n, ok := capNode(caps, "import.path"); ok {
			if path, err := strconv.Unquote(n.Content(src)); err == nil {
				r.Edges = append(r.Edges, RawEdge{Kind: "includes", Raw: path, Line: line(n)})
			}
		}
	})
	r.Chunks = chunkStructured(src, r.Symbols, 40)
	// Go methods are declared separately from their receiver types, potentially
	// in another file. Preserve their package and receiver for the index pass.
	fs := token.NewFileSet()
	if f, _ := parser.ParseFile(fs, "", src, parser.SkipObjectResolution); f != nil && f.Name != nil {
		r.GoPackage = f.Name.Name
		methods := make(map[int]int)
		for i := range r.Symbols {
			if r.Symbols[i].Kind == "method" {
				methods[r.Symbols[i].NameOffset] = i
			}
		}
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv == nil || len(fn.Recv.List) != 1 {
				continue
			}
			t := fn.Recv.List[0].Type
			if p, ok := t.(*ast.StarExpr); ok {
				t = p.X
			}
			switch v := t.(type) {
			case *ast.IndexExpr:
				t = v.X
			case *ast.IndexListExpr:
				t = v.X
			}
			id, ok := t.(*ast.Ident)
			if !ok {
				continue
			}
			pos := fs.Position(fn.Name.Pos())
			if i, ok := methods[pos.Offset+1]; ok {
				r.Symbols[i].GoReceiver = id.Name
			}
		}
	}
	return r, err
}
