package extract

import "testing"

func TestJavaScriptClassFields(t *testing.T) {
	r := mustExtract(t, "javascript", `class Cache {
  limit = 5;
  static defaultLimit = 10;
  method() { const local = 1; }
}`)
	for _, name := range []string{"limit", "defaultLimit"} {
		found := false
		for _, symbol := range r.Symbols {
			if symbol.Name == name && symbol.Kind == "property" && symbol.Parent == "Cache" {
				found = true
			}
		}
		if !found {
			t.Errorf("missing class property %s: %+v", name, r.Symbols)
		}
	}
}
