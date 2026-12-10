package extract

import "testing"

func TestJavaScriptAndTypeScriptReexportsAreDependencies(t *testing.T) {
	for _, lang := range []string{"javascript", "typescript", "tsx"} {
		t.Run(lang, func(t *testing.T) {
			result := mustExtract(t, lang, "import { a } from './input';\nexport { a } from './named';\nexport * from './all';\nexport * as ns from './namespace';\nexport { a };\n")
			got := map[string]int{}
			for _, edge := range result.Edges {
				if edge.Kind == "includes" {
					got[edge.Raw]++
				}
			}
			for _, path := range []string{"./input", "./named", "./all", "./namespace"} {
				if got[path] != 1 {
					t.Errorf("dependency %q count = %d; got %v", path, got[path], got)
				}
			}
			if len(got) != 4 {
				t.Errorf("unexpected dependencies: %v", got)
			}
		})
	}
}
