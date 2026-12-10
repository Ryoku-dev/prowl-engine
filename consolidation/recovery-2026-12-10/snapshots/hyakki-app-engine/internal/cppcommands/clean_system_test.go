package cppcommands

import (
	"path/filepath"
	"testing"
)

func TestKnownSystemRequiresExplicitEnvironmentAndDefaults(t *testing.T) {
	root := t.TempDir()
	cases := []struct {
		name  string
		args  []string
		known bool
	}{
		{"unknown environment", []string{"clang++", "-nostdinc", "-isystem", "sys"}, false},
		{"unknown defaults", []string{"/usr/bin/env", "-i", "clang++", "-isystem", "sys"}, false},
		{"explicit clean", []string{"/usr/bin/env", "-i", "clang++", "-nostdinc", "-isystem", "sys"}, true},
		{"forced filename operand", []string{"/usr/bin/env", "-i", "clang++", "-include", "-nostdinc", "-isystem", "sys"}, false},
		{"imacros filename operand", []string{"/usr/bin/env", "-i", "clang++", "-imacros", "-nostdinc", "-isystem", "sys"}, false},
		{"include directory operand", []string{"/usr/bin/env", "-i", "clang++", "-I", "-nostdinc", "-isystem", "sys"}, false},
		{"output filename operand", []string{"/usr/bin/env", "-i", "clang++", "-o", "-nostdinc", "-isystem", "sys"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			search := parseArguments(root, tc.args)
			paths := CandidatePaths(root, "source.cpp", "value.h", true, search)
			if tc.known {
				if len(paths) != 1 || paths[0] != filepath.Join(root, "sys/value.h") {
					t.Fatalf("paths %+v", paths)
				}
			} else if search.KnownSystem {
				t.Fatal("unexpectedly treated system paths as known")
			} else if len(paths) != 0 && len(search.User) == 0 {
				t.Fatalf("unknown paths returned %+v", paths)
			}
		})
	}
}

func TestUnrelatedOptionOperandsAreNotInterpretedAsFlags(t *testing.T) {
	root := t.TempDir()
	for _, flag := range []string{"-o", "-MF", "-MT", "-MQ", "-x", "-target", "--target", "-arch"} {
		t.Run(flag, func(t *testing.T) {
			search := parseArguments(root, []string{"clang++", flag, "-Iwrong", "-Iright"})
			if !search.Valid || len(search.User) != 1 || search.User[0] != filepath.Join(root, "right") {
				t.Fatalf("%s operand treated as an option: %+v", flag, search)
			}
		})
	}
}

func TestUnrelatedOptionMissingOperandIsInvalid(t *testing.T) {
	for _, flag := range []string{"-o", "-MF", "-MT", "-MQ", "-x", "-target", "--target", "-arch"} {
		if search := parseArguments(t.TempDir(), []string{"clang++", flag}); search.Valid {
			t.Errorf("%s accepted without operand", flag)
		}
	}
}

func TestPrecompiledHeaderOperandIsNotACompilerFlag(t *testing.T) {
	root := t.TempDir()
	search := parseArguments(root, []string{"clang++", "-include-pch", "-Iwrong", "-Iright"})
	if !search.Valid || !search.MacroUnsafe || len(search.User) != 1 || search.User[0] != filepath.Join(root, "right") {
		t.Fatalf("pch operand was interpreted as a flag: %+v", search)
	}
	if parseArguments(root, []string{"clang++", "-include-pch"}).Valid {
		t.Fatal("missing pch operand accepted")
	}
}

func TestSystemAfterDoesNotMasqueradeAsSystemDirectory(t *testing.T) {
	search := parseArguments(t.TempDir(), []string{"/usr/bin/env", "-i", "clang++", "-nostdinc", "-isystem-after", "dir"})
	if search.Valid {
		t.Fatalf("unsupported system-after ordering treated as normal -isystem: %+v", search)
	}
}

func TestToolPassThroughOperandsDoNotBecomeIncludePaths(t *testing.T) {
	root := t.TempDir()
	for _, flag := range []string{"-Xassembler", "-Xlinker", "-mllvm", "-Xcuda-ptxas"} {
		t.Run(flag, func(t *testing.T) {
			search := parseArguments(root, []string{"clang++", flag, "-Iwrong", "-Iright"})
			if !search.Valid || len(search.User) != 1 || search.User[0] != filepath.Join(root, "right") {
				t.Fatalf("%s operand treated as include flag: %+v", flag, search)
			}
			if parseArguments(root, []string{"clang++", flag}).Valid {
				t.Fatalf("%s missing its operand accepted", flag)
			}
		})
	}
}
