package extract

import "testing"

func TestCSharpConstructors(t *testing.T) {
	r := mustExtract(t, "csharp", `class Cache { public Cache() {} static Cache() {} }`)
	count := 0
	for _, symbol := range r.Symbols {
		if symbol.Name == "Cache" && symbol.Kind == "method" && symbol.Parent == "Cache" && symbol.ParentOffset > 0 {
			count++
		}
	}
	if count != 2 {
		t.Fatalf("expected both constructors with owners: %+v", r.Symbols)
	}
}

func TestCSharpMethodOwners(t *testing.T) {
	r := mustExtract(t, "csharp", "class First { void Run() {} } class Second { void Run() {} }")
	owners := map[string]bool{}
	for _, symbol := range r.Symbols {
		if symbol.Name == "Run" && symbol.Kind == "method" && symbol.ParentOffset > 0 {
			owners[symbol.Parent] = true
		}
	}
	if !owners["First"] || !owners["Second"] {
		t.Fatalf("method owners: %+v", r.Symbols)
	}
}
