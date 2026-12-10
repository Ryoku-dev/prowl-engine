package extract

import (
	"reflect"
	"testing"
)

func TestCppPreprocessorMacros(t *testing.T) {
	r := mustExtract(t, "cpp", "#define MAX_LIMIT 73\n#define CLAMP(x, y) ((x) < (y) ? (x) : (y))\n#undef MAX_LIMIT\n")
	for _, name := range []string{"MAX_LIMIT", "CLAMP"} {
		if !has(symNames(r, "macro"), name) {
			t.Errorf("missing macro %s: %+v", name, r.Symbols)
		}
	}
	if len(symNames(r, "macro")) != 2 {
		t.Fatalf("unexpected macros: %+v", r.Symbols)
	}
}

func TestCppLiteralMacroInclude(t *testing.T) {
	src := `#define CONFIG_HEADER "config/local.h"
#include CONFIG_HEADER
#define HEADER "first.h"
#if UNKNOWN
#undef HEADER
#endif
#include HEADER
#define HEADER "second.h"
#undef HEADER
#include HEADER
#define HEADER "third.h"
#include "other.h"
#include HEADER
#define HEADER "fourth.h"
#include HEADER
#define HEADER "not-after-undef.h"
#undef HEADER // explanatory comment
#include HEADER
#define HEADER "not-after-system.h"
#include <system.h>
#include HEADER
#define HEADER "not-after-next.h"
#include_next <system.h>
#include HEADER
#define HEADER "not-after-import.h"
#import "system.h"
#include HEADER
#define HEADER "not-after-conditional.h"
#if FEATURE
#define HEADER "conditional.h"
#endif
#include HEADER
`
	r := mustExtract(t, "cpp", src)
	var paths []string
	for _, e := range r.Edges {
		if e.Kind == "includes" {
			paths = append(paths, e.Raw)
		}
	}
	expected := []string{"config/local.h", "other.h", "fourth.h"}
	if !reflect.DeepEqual(paths, expected) {
		t.Fatalf("includes = %v, want %v", paths, expected)
	}
}

func TestCppAliasedMacroInclude(t *testing.T) {
	src := `#define HEADER REAL_HEADER
#define REAL_HEADER "first.h"
#include HEADER
#define HEADER REAL_HEADER
#define REAL_HEADER "old.h"
#define REAL_HEADER "new.h"
#include HEADER
#define HEADER REAL_HEADER
#define REAL_HEADER "removed.h"
#undef REAL_HEADER
#include HEADER
#define HEADER OTHER
#define OTHER HEADER
#include HEADER
#define HEADER REAL_HEADER
#if UNKNOWN
#define REAL_HEADER "conditional.h"
#endif
#include HEADER
#define REAL_HEADER "not-after-pop.h"
#pragma pop_macro("REAL_HEADER")
#include REAL_HEADER
`
	r := mustExtract(t, "cpp", src)
	var paths []string
	for _, e := range r.Edges {
		if e.Kind == "includes" {
			paths = append(paths, e.Raw)
		}
	}
	if expected := []string{"first.h", "new.h"}; !reflect.DeepEqual(paths, expected) {
		t.Fatalf("includes = %v, want %v", paths, expected)
	}
}

func TestCppMacroIncludesWithComments(t *testing.T) {
	src := `#define HEADER /* alias */ REAL_HEADER // selected header
#define EMPTY
#define REAL_HEADER "config/local.h" /* platform configuration */
#include HEADER
#define OTHER <vendor/path.h> // system header
#include OTHER
#define LITERAL "path//file.h" /* preserve literal contents */
#include LITERAL
#define INVALID REAL/**/_HEADER
#define REAL_HEADER "must-not-resolve.h"
#include INVALID
`
	r := mustExtract(t, "cpp", src)
	var paths []string
	for _, edge := range r.Edges {
		if edge.Kind == "includes" {
			paths = append(paths, edge.Raw)
		}
	}
	if expected := []string{"config/local.h", "path//file.h"}; !reflect.DeepEqual(paths, expected) {
		t.Fatalf("includes = %v, want %v", paths, expected)
	}
}

func TestCppMacroIncludesWithLineSplices(t *testing.T) {
	src := "#define HEADER REAL_\\\nHEADER\n#define REAL_HEADER \"config/local.h\"\n#include HEADER\n#define COMMENT /* comment \\\ncontinued */ <vendor/local.h>\n#include COMMENT\n"
	r := mustExtract(t, "cpp", src)
	var paths []string
	for _, edge := range r.Edges {
		if edge.Kind == "includes" {
			paths = append(paths, edge.Raw)
		}
	}
	if expected := []string{"config/local.h"}; !reflect.DeepEqual(paths, expected) {
		t.Fatalf("includes = %v, want %v", paths, expected)
	}
}

func TestCppConstantPreprocessorBranches(t *testing.T) {
	src := `#define HEADER "live.h"
#if 0
#undef HEADER
int absent;
#include "absent.h"
#elif 1
int present;
#else
int also_absent;
#endif
#include HEADER
#if 1
#define SECOND "second.h"
#else
#define SECOND "wrong.h"
#endif
#include SECOND
#if UNKNOWN
int uncertain;
#elif 1
int uncertain_elif;
#else
int unreachable_else;
#endif
#if UNKNOWN
#if 0
int nested_absent;
#else
int nested_uncertain;
#endif
#endif
`
	r := mustExtract(t, "cpp", src)
	for _, name := range []string{"present", "uncertain", "uncertain_elif", "nested_uncertain"} {
		if !has(symNames(r, "variable"), name) {
			t.Errorf("missing %s", name)
		}
	}
	for _, name := range []string{"absent", "also_absent", "unreachable_else", "nested_absent"} {
		if has(symNames(r, "variable"), name) {
			t.Errorf("inactive symbol %s indexed", name)
		}
	}
	var paths []string
	for _, e := range r.Edges {
		if e.Kind == "includes" {
			paths = append(paths, e.Raw)
		}
	}
	if expected := []string{"live.h", "second.h"}; !reflect.DeepEqual(paths, expected) {
		t.Fatalf("includes = %v, want %v", paths, expected)
	}
}

func TestCppPreprocessorLogicalConditions(t *testing.T) {
	src := `#if 0 && FEATURE
int never_and;
#else
int always_else;
#endif
#if 1 || FEATURE
int always_or;
#else
int never_else;
#endif
#if !(0 || (1 && 1))
int never_nested;
#else
int always_nested;
#endif
#if FEATURE && 1
int may_and;
#else
int may_else;
#endif
#if FEATURE || 0
int may_or;
#endif
#if FEATURE == 0
int may_compare;
#endif
`
	r := mustExtract(t, "cpp", src)
	for _, n := range []string{"always_else", "always_or", "always_nested", "may_and", "may_else", "may_or", "may_compare"} {
		if !has(symNames(r, "variable"), n) {
			t.Errorf("missing potentially active %s", n)
		}
	}
	for _, n := range []string{"never_and", "never_else", "never_nested"} {
		if has(symNames(r, "variable"), n) {
			t.Errorf("included inactive %s", n)
		}
	}
}

func TestCppIntegerPreprocessorConditions(t *testing.T) {
	src := `#if 42
int decimal_live;
#else
int decimal_dead;
#endif
#if 0x00UL || 00'0
int zero_dead;
#else
int zero_live;
#endif
#if 0b10'01ULL && 077 && 0xABCDEF12345678901234567890
int literal_live;
#else
int literal_dead;
#endif
#if FEATURE == 2
int unknown_live;
#else
int unknown_else;
#endif
`
	r := mustExtract(t, "cpp", src)
	for _, name := range []string{"decimal_live", "zero_live", "literal_live", "unknown_live", "unknown_else"} {
		if !has(symNames(r, "variable"), name) {
			t.Errorf("missing %s", name)
		}
	}
	for _, name := range []string{"decimal_dead", "zero_dead", "literal_dead"} {
		if has(symNames(r, "variable"), name) {
			t.Errorf("inactive symbol %s indexed", name)
		}
	}
}

func TestCppLiteralPreprocessorComparisons(t *testing.T) {
	src := `#if 2 == 3
int dead_equal;
#else
int live_equal;
#endif
#if 0x10UL >= 020 && 1 != 0
int live_compare;
#else
int dead_compare;
#endif
#if UNKNOWN == 0
int unknown_compare;
#else
int unknown_alternative;
#endif
#if 0xffffffffffffffffULL > 1
int wide_unknown;
#else
int wide_alternative;
#endif
#if -1 < 1U
int signed_unknown;
#else
int signed_alternative;
#endif
#if 'a' == 97
int character_unknown;
#else
int character_alternative;
#endif
`
	r := mustExtract(t, "cpp", src)
	for _, n := range []string{"live_equal", "live_compare", "unknown_compare", "unknown_alternative", "wide_unknown", "wide_alternative", "signed_unknown", "signed_alternative", "character_unknown", "character_alternative"} {
		if !has(symNames(r, "variable"), n) {
			t.Errorf("missing %s", n)
		}
	}
	for _, n := range []string{"dead_equal", "dead_compare"} {
		if has(symNames(r, "variable"), n) {
			t.Errorf("inactive symbol %s indexed", n)
		}
	}
}

func TestCppAngleHeaderMacroInclude(t *testing.T) {
	src := `#define HEADER <project/config.h>
#define ALIAS HEADER
#include ALIAS
#define MALFORMED <foo.h> trailing
#include MALFORMED
`
	r := mustExtract(t, "cpp", src)
	var paths []string
	for _, edge := range r.Edges {
		if edge.Kind == "includes" {
			paths = append(paths, edge.Raw)
		}
	}
	if len(paths) != 0 {
		t.Fatalf("angle includes must not be resolved as quoted paths: %v", paths)
	}
	if got := edgeRaws(r, "includes_system"); len(got) != 1 || got[0] != "project/config.h" {
		t.Fatalf("angle header macro lost its flavor: %v", got)
	}
}

func TestCppCompilerMacrosRequireKnownInitialState(t *testing.T) {
	for _, src := range []string{
		"#define HEADER \"local.h\"\n#undef HEADER\n#include HEADER\n",
		"#include \"other.h\"\n#include HEADER\n",
		"#if UNKNOWN\n#include HEADER\n#endif\n",
	} {
		r := mustExtract(t, "cpp", src)
		if got := edgeRaws(r, "includes_compiler_macro"); len(got) != 0 {
			t.Fatalf("unsafe compiler macro: %q => %v", src, got)
		}
	}
	r := mustExtract(t, "cpp", "#include HEADER\n")
	if got := edgeRaws(r, "includes_compiler_macro"); len(got) != 1 || got[0] != "HEADER" {
		t.Fatalf("initial macro include: %v", got)
	}
}

func TestCppCompilerMacrosRejectPragmaOperators(t *testing.T) {
	for _, src := range []string{
		"_Pragma(\"pop_macro(\\\"HEADER\\\")\")\n#include HEADER\n",
		"_Pra\\\ngma(\"pop_macro(\\\"HEADER\\\")\")\n#include HEADER\n",
		"#define JOIN(a,b) a##b\nJOIN(_Pr,agma)(\"pop_macro(\\\"HEADER\\\")\")\n#include HEADER\n",
	} {
		r := mustExtract(t, "cpp", src)
		for _, edge := range r.Edges {
			if edge.Kind == "includes_compiler_macro" || edge.Kind == "includes_compiler_macro_direct" {
				t.Fatalf("unsafe macro edge for %q: %+v", src, edge)
			}
		}
	}
}
