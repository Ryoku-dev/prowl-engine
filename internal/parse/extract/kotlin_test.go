package extract

import (
	"strings"
	"testing"

	"github.com/neur0map/prowl/internal/parse"
)

func TestKotlinExtractor(t *testing.T) {
	src := "package com.foo.bar\n" +
		"import com.baz.Qux\n" +
		"import com.baz.util.*\n" +
		"import com.baz.Helper as H\n" +
		"interface Greeter { fun greet(): String }\n" +
		"object Singleton { fun run() {} }\n" +
		"enum class Status { ON, OFF }\n" +
		"class Mailer(val x: Int) : Greeter {\n" +
		"  fun send(n: Int): Boolean {\n" +
		"    if (n > 0) { for (i in 0..n) {} }\n" +
		"    return true\n" +
		"  }\n" +
		"}\n" +
		"fun helper(a: Int): Int { return a }\n"
	r := mustExtract(t, "kotlin", src)

	if !has(symNames(r, "class"), "Mailer") {
		t.Errorf("classes = %v, want Mailer", symNames(r, "class"))
	}
	if !has(symNames(r, "object"), "Singleton") {
		t.Errorf("objects = %v, want Singleton", symNames(r, "object"))
	}
	if !has(symNames(r, "enum"), "Status") {
		t.Errorf("enums = %v, want Status", symNames(r, "enum"))
	}
	if !has(symNames(r, "function"), "send") || !has(symNames(r, "function"), "helper") {
		t.Errorf("functions = %v, want send and helper", symNames(r, "function"))
	}

	// non-wildcard, wildcard, and aliased imports are all FQCN edges; the wildcard
	// keeps a trailing .* (matching the Java wildcard form). The alias is not an edge.
	for _, want := range []string{"com.baz.Qux", "com.baz.util.*"} {
		if !has(edgeRaws(r, "includes"), want) {
			t.Errorf("imports = %v, want %q", edgeRaws(r, "includes"), want)
		}
	}
	if has(edgeRaws(r, "includes"), "H") {
		t.Errorf("alias should not be an import edge: %v", edgeRaws(r, "includes"))
	}

	// send: if + for = 2 decisions -> complexity 3.
	for _, s := range r.Symbols {
		if s.Name == "send" && s.Complexity != 3 {
			t.Errorf("send complexity = %d, want 3", s.Complexity)
		}
	}
}

func TestKotlinRecoveryRejectsNewErrors(t *testing.T) {
	original := []byte("class Good {}\nval broken =")
	retry := []byte("class Good { \nval broken =")
	before, err := parse.Parse("kotlin", original)
	if err != nil {
		t.Fatal(err)
	}
	defer before.Close()
	after, err := parse.Parse("kotlin", retry)
	if err != nil {
		t.Fatal(err)
	}
	defer after.Close()
	offsets := make([]int, len(retry)+1)
	for i := range offsets {
		offsets[i] = i
	}
	if kotlinErrorsImproved(before.RootNode(), after.RootNode(), offsets) {
		t.Fatal("accepted retry that damages previously valid code")
	}
}

func TestKotlinRecoveryPreservesOriginalPositions(t *testing.T) {
	for _, src := range []string{
		`class Outer { val value="}"; class Inner { val value=2 } }`,
		"class Outer { val value=1; /* } */ class Inner { val value=2 } }",
		`class Outer { val value=1; class Inner { val value=2}}`,
	} {
		r := mustExtract(t, "kotlin", src)
		found := 0
		for _, s := range r.Symbols {
			if s.Name != "value" || s.Kind != "variable" {
				continue
			}
			want := "Outer"
			if s.NameOffset-1 > strings.Index(src, "class Inner") {
				want = "Inner"
			}
			if s.Parent != want || s.NameOffset < 1 || !strings.HasPrefix(src[s.NameOffset-1:], "value") {
				t.Errorf("source %q: incorrect symbol %+v", src, s)
			}
			found++
		}
		if found != 2 {
			t.Errorf("source %q: found %d values, symbols %+v", src, found, r.Symbols)
		}
	}
}

func TestKotlinSingleLineNestedClasses(t *testing.T) {
	src := `class Outer { val value=1; class Inner { val value=2 } }`
	r := mustExtract(t, "kotlin", src)
	owners := map[int]string{}
	for _, s := range r.Symbols {
		if s.Kind == "variable" && s.Name == "value" {
			owners[s.NameOffset] = s.Parent
			if s.StartLine != 1 || s.EndLine != 1 {
				t.Errorf("unexpected lines: %+v", s)
			}
		}
	}
	if len(owners) != 2 || owners[19] != "Outer" || owners[46] != "Inner" {
		t.Fatalf("owners and original byte offsets = %v", owners)
	}
}

func TestKotlinRecoveryWithIncompleteNeighbor(t *testing.T) {
	for _, suffix := range []string{"\nval unfinished =", "\nfun unfinished(", "\nclass Incomplete { val x ="} {
		src := `class Outer { val value=1; class Inner { val value=2 } }` + suffix
		r := mustExtract(t, "kotlin", src)
		owners := map[int]string{}
		for _, s := range r.Symbols {
			if s.Kind == "variable" && s.Name == "value" {
				owners[s.NameOffset] = s.Parent
			}
		}
		if len(owners) != 2 || owners[19] != "Outer" || owners[46] != "Inner" {
			t.Errorf("suffix %q: owners = %v; symbols = %+v", suffix, owners, r.Symbols)
		}
	}
}

func TestKotlinConstructorProperties(t *testing.T) {
	src := `class Outer(val value: Int, ignored: Int, var label: String) { class Inner(val value: Int) { val other = 1 } }`
	r := mustExtract(t, "kotlin", src)
	got := make(map[int]string)
	for _, symbol := range r.Symbols {
		if symbol.Kind != "variable" {
			continue
		}
		if symbol.Name == "ignored" {
			t.Errorf("ordinary constructor parameter indexed as a property: %+v", symbol)
		}
		got[symbol.NameOffset] = symbol.Parent + "." + symbol.Name
	}
	for _, want := range []struct {
		offset int
		name   string
	}{
		{strings.Index(src, "value") + 1, "Outer.value"},
		{strings.Index(src, "label") + 1, "Outer.label"},
		{strings.LastIndex(src, "value") + 1, "Inner.value"},
		{strings.Index(src, "other") + 1, "Inner.other"},
	} {
		if got[want.offset] != want.name {
			t.Errorf("property at %d = %q, want %q; all: %v", want.offset, got[want.offset], want.name, got)
		}
	}
}
