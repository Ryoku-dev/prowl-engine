package extract

import "testing"

func TestPythonAliasedImportsAreDependencies(t *testing.T) {
	result := mustExtract(t, "python", "import pkg.first as first, pkg.second as second\nimport pkg.third\n")
	got := map[string]int{}
	for _, edge := range result.Edges {
		if edge.Kind == "includes" {
			got[edge.Raw]++
		}
	}
	for _, name := range []string{"pkg.first", "pkg.second", "pkg.third"} {
		if got[name] != 1 {
			t.Errorf("dependency %q count = %d; got %v", name, got[name], got)
		}
	}
}

func TestPythonFromImportSubmoduleCandidates(t *testing.T) {
	result := mustExtract(t, "python", "from . import api as a, worker\nfrom ..pkg import service as svc\nfrom pkg import api\nfrom pkg import *\n")
	got := map[string]int{}
	for _, edge := range result.Edges {
		if edge.Kind == "includes" {
			got[edge.Raw]++
		}
	}
	for _, name := range []string{".api", ".worker", "..pkg.service", "pkg.api"} {
		if got[name] != 1 {
			t.Errorf("dependency %q count = %d; got %v", name, got[name], got)
		}
	}
	if got["pkg.*"] != 0 {
		t.Errorf("wildcard is not a submodule candidate: %v", got)
	}
}
