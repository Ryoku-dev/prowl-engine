package extract

import "testing"

func TestPrivateClassFields(t *testing.T) {
	for _, lang := range []string{"javascript", "typescript", "tsx"} {
		t.Run(lang, func(t *testing.T) {
			r := mustExtract(t, lang, `class Cache { #limit = 1; #reset() {} }`)
			for _, v := range []struct{ name, kind string }{{"#limit", "property"}, {"#reset", "method"}} {
				found := false
				for _, s := range r.Symbols {
					if s.Name == v.name && s.Kind == v.kind && s.Parent == "Cache" {
						found = true
					}
				}
				if !found {
					t.Errorf("missing %s: %+v", v.name, r.Symbols)
				}
			}
		})
	}
}
