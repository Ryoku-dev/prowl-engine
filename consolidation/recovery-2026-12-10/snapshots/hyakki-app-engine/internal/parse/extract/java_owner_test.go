package extract

import "testing"

func TestJavaMethodOwners(t *testing.T) {
	r := mustExtract(t, "java", "class First { void run() {} } class Second { void run() {} }")
	owners := map[string]bool{}
	for _, s := range r.Symbols {
		if s.Name == "run" && s.Kind == "method" && s.ParentOffset > 0 {
			owners[s.Parent] = true
		}
	}
	if !owners["First"] || !owners["Second"] {
		t.Fatalf("method owners: %+v", r.Symbols)
	}
}
