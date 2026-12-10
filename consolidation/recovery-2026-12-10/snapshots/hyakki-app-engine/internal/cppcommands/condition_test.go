package cppcommands

import (
	"strings"
	"testing"
)

func TestConditionAtExplicitCompilerMacros(t *testing.T) {
	source := []byte("#if FEATURE\n#include <one.h>\n#elif defined(OTHER)\n#include <two.h>\n#else\n#include <three.h>\n#endif\n")
	for _, tc := range []struct {
		name string
		args []string
		want []int
	}{
		{"first", []string{"clang++", "-DFEATURE=1"}, []int{1, -1, -1}},
		{"second", []string{"clang++", "-UFEATURE", "-DOTHER"}, []int{-1, 1, -1}},
		{"else", []string{"clang++", "-UFEATURE", "-UOTHER"}, []int{-1, -1, 1}},
		{"unknown", []string{"clang++"}, []int{0, 0, 0}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := parseArguments(t.TempDir(), tc.args)
			for i, line := range []int{2, 4, 6} {
				if got := ConditionAt(source, line, cmd); got != tc.want[i] {
					t.Errorf("line %d = %d, want %d", line, got, tc.want[i])
				}
			}
		})
	}
}

func TestConditionAtPriorMacroMutationsAreUnknown(t *testing.T) {
	cmd := parseArguments(t.TempDir(), []string{"clang++", "-DFEATURE=1"})
	for _, prior := range []string{"#define FEATURE 0", "#undef FEATURE", "#include <header.h>"} {
		source := []byte(prior + "\n#if FEATURE\n#include <conditional.h>\n#endif\n")
		if got := ConditionAt(source, 3, cmd); got != 0 {
			t.Errorf("prior %q gave %d, want unknown", prior, got)
		}
	}
}

func TestConditionAtIgnoresDirectivesInsideComments(t *testing.T) {
	cmd := parseArguments(t.TempDir(), []string{"clang++", "-DFEATURE=0"})
	source := []byte("#if FEATURE\n/*\n#endif\n*/\n#include \"target.h\"\n#endif\n")
	got := ConditionAt(CompactConditionSource(source), 5, cmd)
	if got != -1 {
		t.Fatalf("commented #endif broke inactive branch: got %d", got)
	}
}

func TestConditionAtUnsupportedLexicalFormsStayUnknown(t *testing.T) {
	cmd := parseArguments(t.TempDir(), []string{"clang++", "-DFEATURE=0"})
	for _, prefix := range []string{"// comment \\\n#endif", "auto s = R\"tag(\n#endif\n)tag\";", "%:endif", "??=endif"} {
		source := []byte("#if FEATURE\n" + prefix + "\n#include \"target.h\"\n#endif\n")
		line := strings.Count(string(source[:strings.Index(string(source), "#include")]), "\n") + 1
		if got := ConditionAt(CompactConditionSource(source), line, cmd); got != 0 {
			t.Errorf("prefix %q: got %d, want unknown", prefix, got)
		}
	}
}

func TestConditionIdentifierStartingWithDefined(t *testing.T) {
	cmd := parseArguments(t.TempDir(), []string{"clang++", "-DdefinedFOO=0", "-DFOO=1"})
	source := []byte("#if definedFOO\n#include \"wrong.h\"\n#endif\n")
	if got := ConditionAt(CompactConditionSource(source), 2, cmd); got != -1 {
		t.Fatalf("definedFOO parsed as defined(FOO): %d", got)
	}
}
