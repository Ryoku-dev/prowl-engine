package extract

import "testing"

func TestJavaScriptFamilyStaticModuleCalls(t *testing.T) {
	for _, lang := range []string{"javascript", "typescript", "tsx"} {
		t.Run(lang, func(t *testing.T) {
			result := mustExtract(t, lang, "const a = require('./sync');\nconst b = import('./async');\nconst c = import(name);\nconst d = other('./not-module');\nconst e = require(variable, './not-first');\n")
			got := map[string]int{}
			for _, edge := range result.Edges {
				if edge.Kind == "includes" {
					got[edge.Raw]++
				}
			}
			if got["./sync"] != 1 || got["./async"] != 1 || len(got) != 2 {
				t.Fatalf("module edges = %v", got)
			}
		})
	}
}
