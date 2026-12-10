package query

import "testing"

func TestElixirSyntaxCallPositions(t *testing.T) {
	source := "defmodule Example do\n def save(x), do: x\n def run() do\n  # save()\n  x = \"save()\"\n  save(1)\n  Thing.save(2)\n  save 3\n end\nend\n"
	got, ok := syntaxCallPositions("example.ex", source, "save", false)
	if !ok || len(got) != 3 || len(got[5]) != 1 || len(got[6]) != 1 || len(got[7]) != 1 {
		t.Fatalf("calls %v, checked %v", got, ok)
	}
	direct, ok := syntaxCallPositions("example.ex", source, "save", true)
	if !ok || len(direct) != 2 || len(direct[5]) != 1 || len(direct[7]) != 1 {
		t.Fatalf("direct %v, checked %v", direct, ok)
	}
}

func TestElixirGuardCallsAreNotDefinitions(t *testing.T) {
	source := "defmodule Example do\n def save(x) when is_valid(x), do: save(x)\nend\n"
	for _, name := range []string{"save", "is_valid"} {
		got, ok := syntaxCallPositions("example.ex", source, name, false)
		if !ok || len(got[1]) != 1 {
			t.Fatalf("%s: %v, checked %v", name, got, ok)
		}
	}
}
