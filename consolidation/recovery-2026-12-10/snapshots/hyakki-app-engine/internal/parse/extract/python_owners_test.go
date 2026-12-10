package extract

import "testing"

func TestPythonDefinitionOwners(t *testing.T) {
	source := "class Outer:\n    def shared(self):\n        def local(): pass\n    class Inner:\n        def shared(self): pass\ndef top():\n    class Local:\n        def shared(self): pass\n"
	r := mustExtract(t, "python", source)
	want := map[string][]string{"Outer": {""}, "Inner": {"Outer"}, "Local": {""}, "shared": {"Outer", "Inner", "Local"}, "local": {""}, "top": {""}}
	for _, symbol := range r.Symbols {
		owners, ok := want[symbol.Name]
		if !ok || len(owners) == 0 {
			t.Fatalf("unexpected symbol: %+v", symbol)
		}
		if symbol.Parent != owners[0] {
			t.Errorf("%s parent = %q, want %q", symbol.Name, symbol.Parent, owners[0])
		}
		if symbol.Parent != "" && symbol.ParentOffset == 0 {
			t.Errorf("%s has owner without location", symbol.Name)
		}
		want[symbol.Name] = owners[1:]
	}
	for name, owners := range want {
		if len(owners) != 0 {
			t.Errorf("missing %s: %v", name, owners)
		}
	}
}
