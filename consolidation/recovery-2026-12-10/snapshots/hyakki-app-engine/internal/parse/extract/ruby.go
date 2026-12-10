package extract

import (
	sitter "github.com/alexaandru/go-tree-sitter-bare"
	"strings"
)

func init() { register(rubyExtractor{}) }

type rubyExtractor struct{}

func (rubyExtractor) Lang() string { return "ruby" }

const rubySCM = `
(method name: (identifier) @method.name) @method.def
(singleton_method name: (identifier) @method.name) @method.def
(class name: (_) @class.name) @class.def
(module name: (_) @module.name) @module.def
(assignment left: (constant) @variable.name) @variable.def
(call method: (identifier) @req.fn arguments: (argument_list (string (string_content) @req.arg)))
(call method: (identifier) @attr.fn arguments: (argument_list) @attr.args) @attr.call
`

func (rubyExtractor) Extract(src []byte) (Result, error) {
	var r Result
	err := queryEach("ruby", src, []byte(rubySCM), func(caps []capture) {
		if n, ok := capNode(caps, "variable.name"); ok && !variableInsideCallable(n) {
			addOwnedVariable(&r, caps, src, "ruby")
		}
		if n, ok := capNode(caps, "method.name"); ok {
			end, cx, sig := line(n), 1, ""
			if d, ok := capNode(caps, "method.def"); ok {
				end, cx, sig = endLine(d), complexity(d, "ruby"), signatureOf(d, src)
			}
			symbol := Symbol{Name: n.Content(src), Kind: "method", Signature: sig, StartLine: line(n), EndLine: end, Complexity: cx, NameOffset: int(n.StartByte()) + 1}
			if d := n.Parent(); d.Type() == "method" || (d.Type() == "singleton_method" && d.NamedChildCount() > 0 && d.NamedChild(0).Type() == "self") {
				for parent := d.Parent(); !parent.IsNull(); parent = parent.Parent() {
					switch parent.Type() {
					case "method", "singleton_method", "lambda", "block":
						goto methodOwnerDone
					case "class", "module":
						owner := parent.ChildByFieldName("name")
						if !owner.IsNull() {
							symbol.Parent = owner.Content(src)
							symbol.ParentOffset = int(owner.StartByte()) + 1
						}
						goto methodOwnerDone
					}
				}
			}
		methodOwnerDone:
			r.Symbols = append(r.Symbols, symbol)
		}
		for _, item := range []struct{ name, def, kind string }{{"class.name", "class.def", "class"}, {"module.name", "module.def", "module"}} {
			n, ok := capNode(caps, item.name)
			if !ok {
				continue
			}
			addNamed(&r, caps, src, item.name, item.def, item.kind, "ruby")
			if n.Type() != "constant" {
				continue
			}
			for parent := n.Parent().Parent(); !parent.IsNull(); parent = parent.Parent() {
				switch parent.Type() {
				case "method", "singleton_method", "lambda", "block":
					goto namespaceOwnerDone
				case "class", "module":
					owner := parent.ChildByFieldName("name")
					if !owner.IsNull() {
						r.Symbols[len(r.Symbols)-1].Parent = owner.Content(src)
						r.Symbols[len(r.Symbols)-1].ParentOffset = int(owner.StartByte()) + 1
					}
					goto namespaceOwnerDone
				}
			}
		namespaceOwnerDone:
		}
		if fn, ok := capNode(caps, "req.fn"); ok {
			if name := fn.Content(src); (name == "require" || name == "require_relative") && fn.Parent().ChildByFieldName("receiver").IsNull() {
				if a, ok := capNode(caps, "req.arg"); ok {
					if a.Parent().NamedChildCount() != 1 || strings.Contains(a.Content(src), `\`) {
						return
					}
					kind := "includes"
					if name == "require_relative" {
						kind = "includes_relative"
					}
					r.Edges = append(r.Edges, RawEdge{Kind: kind, Raw: a.Content(src), Line: line(a)})
				}
			}
		}
		if fn, ok := capNode(caps, "attr.fn"); ok {
			if call, ok := capNode(caps, "attr.call"); ok {
				if args, ok := capNode(caps, "attr.args"); ok {
					rubyAttributes(&r, call, fn, args, src)
				}
			}
		}
	})
	r.Chunks = chunkStructured(src, r.Symbols, 40)
	return r, err
}

func rubyAttributes(r *Result, call, fn, args sitter.Node, src []byte) {
	kind := fn.Content(src)
	if kind != "attr_reader" && kind != "attr_writer" && kind != "attr_accessor" {
		return
	}
	if !call.ChildByFieldName("receiver").IsNull() {
		return
	}
	var owner sitter.Node
	for p := call.Parent(); !p.IsNull(); p = p.Parent() {
		switch p.Type() {
		case "method", "singleton_method", "lambda", "block":
			return
		case "class", "module":
			owner = p
			goto found
		}
	}
	return
found:
	ownerName := owner.ChildByFieldName("name")
	if ownerName.IsNull() {
		return
	}
	for i := uint32(0); i < args.NamedChildCount(); i++ {
		n := args.NamedChild(i)
		name, offset := "", 0
		switch n.Type() {
		case "simple_symbol":
			name, offset = strings.TrimPrefix(n.Content(src), ":"), int(n.StartByte())+2
		case "string":
			if n.NamedChildCount() == 1 && n.NamedChild(0).Type() == "string_content" {
				content := n.NamedChild(0)
				name, offset = content.Content(src), int(content.StartByte())+1
			}
		}
		if name == "" || strings.Contains(name, "\\") {
			continue
		}
		add := func(value string) {
			r.Symbols = append(r.Symbols, Symbol{Name: value, Kind: "method", Signature: call.Content(src), StartLine: line(n), EndLine: endLine(n), NameOffset: offset, Parent: ownerName.Content(src), ParentOffset: int(ownerName.StartByte()) + 1})
		}
		if kind != "attr_writer" {
			add(name)
		}
		if kind != "attr_reader" {
			add(name + "=")
		}
	}
}
