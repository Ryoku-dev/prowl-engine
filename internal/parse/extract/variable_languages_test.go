package extract

import "testing"

func TestLanguageFieldsAndConstants(t *testing.T) {
	for _, tc := range []struct {
		lang, source string
		want, absent []string
	}{
		{"java", "class A { static final int MAX=1, OTHER=2; int field; void f(){int local=1;} }", []string{"MAX", "OTHER", "field"}, []string{"local"}},
		{"kotlin", "const val MAX=1\nvar x=2\nclass C { val field=1; fun f(){val local=2} }", []string{"MAX", "x", "field"}, []string{"local"}},
		{"php", "<?php const MAX=1, OTHER=2; class C { const FOO=1; public int $field=0; function f(){ $local=2;} }", []string{"MAX", "OTHER", "FOO", "field"}, []string{"local"}},
		{"ruby", "MAX = 1\nclass C\n VAL = 2\n def f\n local = 2\n end\nend\n", []string{"MAX", "VAL"}, []string{"local"}},
		{"csharp", "class C { public const int MAX=1, OTHER=2; int field; void F(){int local=1;} }", []string{"MAX", "OTHER", "field"}, []string{"local"}},
		{"cpp", "int x, y=1; const int MAX=1; int *ptr; class C { int field; static const int SIZE=1; }; void f(){int local;}\n", []string{"x", "y", "MAX", "ptr", "field", "SIZE"}, []string{"local"}},
	} {
		t.Run(tc.lang, func(t *testing.T) {
			r := mustExtract(t, tc.lang, tc.source)
			got := symNames(r, "variable")
			for _, v := range tc.want {
				if !has(got, v) {
					t.Errorf("missing %s: %v", v, got)
				}
			}
			for _, v := range tc.absent {
				if has(got, v) {
					t.Errorf("unexpected local %s: %v", v, got)
				}
			}
		})
	}
}

func TestKotlinDoesNotIndexAccessorOrInitializerLocals(t *testing.T) {
	source := "class A { val foo: Int get() { val local = 1; return local }; val bar = run { val nested=1; nested }; init { val inside=1 } }"
	got := symNames(mustExtract(t, "kotlin", source), "variable")
	for _, name := range []string{"foo", "bar"} {
		if !has(got, name) {
			t.Errorf("missing property %s: %v", name, got)
		}
	}
	for _, name := range []string{"local", "nested", "inside"} {
		if has(got, name) {
			t.Errorf("indexed local %s: %v", name, got)
		}
	}
}

func TestCppIndexesPointerAndArrayDeclarationsOnce(t *testing.T) {
	source := "int *ptr = nullptr; int xs[2]; class C { int *field; int values[2]; }; void f(){ int xs[2]; }"
	got := mustExtract(t, "cpp", source)
	for _, name := range []string{"ptr", "xs", "field", "values"} {
		var matches []Symbol
		for _, symbol := range got.Symbols {
			if symbol.Kind == "variable" && symbol.Name == name {
				matches = append(matches, symbol)
			}
		}
		if len(matches) != 1 {
			t.Errorf("%s: expected one declaration, got %+v", name, matches)
		}
		if (name == "field" || name == "values") && len(matches) == 1 && matches[0].Parent != "C" {
			t.Errorf("%s: missing class parent: %+v", name, matches[0])
		}
	}
}

func TestValueDeclaringOwner(t *testing.T) {
	for _, tc := range []struct{ lang, source string }{
		{"java", "class Outer { int item; class Inner { int item; } }"},
		{"kotlin", "class Outer {\n val item=1\n class Inner {\n  val item=2\n }\n}"},
		{"php", "<?php class Outer { public $item; } class Inner { public $item; }"},
		{"ruby", "class Outer\n ITEM=1\n class Inner\n ITEM=2\n end\nend"},
		{"csharp", "class Outer { int item; class Inner { int item; } }"},
	} {
		t.Run(tc.lang, func(t *testing.T) {
			r := mustExtract(t, tc.lang, tc.source)
			got := map[string]int{}
			for _, s := range r.Symbols {
				if s.Kind == "variable" {
					got[s.Parent]++
				}
			}
			if got["Outer"] != 1 || got["Inner"] != 1 {
				t.Fatalf("owners %v: %+v", got, r.Symbols)
			}
		})
	}
}
