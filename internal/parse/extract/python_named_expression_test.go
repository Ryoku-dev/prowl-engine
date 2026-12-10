package extract

import "testing"

func TestPythonNamedExpressionsRespectScope(t *testing.T) {
	source := `if (match := find()):
    pass
values = [x for x in items if (last := x)]
class Outer:
    if (field := find()):
        pass
    def method(self):
        if (local := find()):
            pass
def helper():
    if (other_local := find()):
        pass
`
	result := mustExtract(t, "python", source)
	found := map[string]Symbol{}
	for _, symbol := range result.Symbols {
		if symbol.Kind == "variable" {
			found[symbol.Name] = symbol
		}
	}
	if v, ok := found["match"]; !ok || v.Parent != "" || v.NameOffset == 0 {
		t.Errorf("module assignment: %+v", v)
	}
	if v, ok := found["last"]; !ok || v.Parent != "" || v.NameOffset == 0 {
		t.Errorf("comprehension assignment: %+v", v)
	}
	if v, ok := found["field"]; !ok || v.Parent != "Outer" || v.ParentOffset == 0 {
		t.Errorf("class assignment: %+v", v)
	}
	for _, name := range []string{"local", "other_local"} {
		if _, ok := found[name]; ok {
			t.Errorf("indexed function local %s", name)
		}
	}
}
