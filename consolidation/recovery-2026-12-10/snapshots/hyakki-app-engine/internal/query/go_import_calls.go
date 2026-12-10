package query

import (
	"go/ast"
	"go/parser"
	"go/token"
	"strconv"
)

func goTopLevelFunction(source, symbol string, line int) bool {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "target.go", source, 0)
	if err != nil {
		return false
	}
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if ok && fn.Recv == nil && fn.Name.Name == symbol && fset.PositionFor(fn.Name.Pos(), false).Line == line {
			return true
		}
	}
	return false
}

func goPackageName(source string) string {
	file, err := parser.ParseFile(token.NewFileSet(), "target.go", source, parser.PackageClauseOnly)
	if err != nil || file.Name == nil {
		return ""
	}
	return file.Name.Name
}

func goImportPaths(source string) []string {
	file, err := parser.ParseFile(token.NewFileSet(), "source.go", source, parser.ImportsOnly)
	if err != nil {
		return nil
	}
	var paths []string
	for _, spec := range file.Imports {
		if value, err := strconv.Unquote(spec.Path.Value); err == nil {
			paths = append(paths, value)
		}
	}
	return paths
}

// goImportCallLines finds candidates through a matching Go import. A complete
// file and exact import path are required; an optional known package name also
// enables unaliased imports. Dot imports can be ambiguous with other imports.
// Callers must only use this for exported package-level functions, not methods.
type goCallPosition struct {
	Line   int
	Column int
}

func goImportCallLines(source, symbol, targetImportPath string, targetPackageName ...string) (map[int]bool, bool) {
	positions, ok := goImportCallPositions(source, symbol, targetImportPath, targetPackageName...)
	if !ok {
		return nil, false
	}
	lines := make(map[int]bool)
	for p := range positions {
		lines[p.Line] = true
	}
	return lines, true
}

func goImportCallPositions(source, symbol, targetImportPath string, targetPackageName ...string) (map[goCallPosition]bool, bool) {
	if symbol == "" || targetImportPath == "" || !ast.IsExported(symbol) {
		return nil, false
	}
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "source.go", source, 0)
	if err != nil {
		return nil, false
	}
	aliases := make(map[string]bool)
	dotImport := false
	for _, spec := range file.Imports {
		importPath, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			return nil, false
		}
		// An import path's final component is not necessarily its package name.
		if importPath != targetImportPath {
			continue
		}
		if spec.Name == nil {
			if len(targetPackageName) == 1 && ast.IsExported(symbol) && token.IsIdentifier(targetPackageName[0]) {
				aliases[targetPackageName[0]] = true
			}
		} else if spec.Name.Name == "." {
			dotImport = true
		} else if spec.Name.Name != "_" {
			aliases[spec.Name.Name] = true
		}
	}
	positions := make(map[goCallPosition]bool)
	addPosition := func(pos token.Pos) {
		p := fset.PositionFor(pos, false)
		positions[goCallPosition{Line: p.Line, Column: p.Column}] = true
	}
	ast.Inspect(file, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		var expr ast.Expr = call.Fun
		for {
			switch e := expr.(type) {
			case *ast.ParenExpr:
				expr = e.X
			case *ast.IndexExpr:
				expr = e.X
			case *ast.IndexListExpr:
				expr = e.X
			default:
				goto unwrapped
			}
		}
	unwrapped:
		if id, ok := expr.(*ast.Ident); ok && dotImport && id.Name == symbol && id.Obj == nil {
			addPosition(id.Pos())
		}
		selector, ok := expr.(*ast.SelectorExpr)
		if !ok || selector.Sel.Name != symbol {
			return true
		}
		qualifier := selector.X
		for {
			p, ok := qualifier.(*ast.ParenExpr)
			if !ok {
				break
			}
			qualifier = p.X
		}
		id, ok := qualifier.(*ast.Ident)
		if ok && aliases[id.Name] && id.Obj == nil {
			addPosition(selector.Sel.Pos())
		}
		return true
	})
	return positions, true
}
